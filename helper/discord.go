package main

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// IPC opcodes of Discord's local RPC.
const (
	opHandshake = 0
	opFrame     = 1
	opClose     = 2
	opPing      = 3
	opPong      = 4
)

var scopes = []string{"rpc", "identify", "rpc.voice.read", "rpc.voice.write"}

// The redirect URI the setup guide has you add to your Discord app.
const redirectURI = "http://localhost"

var channelEvents = []string{"VOICE_STATE_CREATE", "VOICE_STATE_UPDATE", "VOICE_STATE_DELETE", "SPEAKING_START", "SPEAKING_STOP"}

// Config is saved in %APPDATA%\Crosstalk\config.json.
type Config struct {
	ClientID     string    `json:"clientId"`
	ClientSecret string    `json:"clientSecret"`
	AccessToken  string    `json:"accessToken,omitempty"`
	RefreshToken string    `json:"refreshToken,omitempty"`
	Expiry       time.Time `json:"expiry,omitempty"`
}

// Action is a request from the widget.
type Action struct {
	Op     string  `json:"op"` // mute, deaf, userVolume, userMute, leave, reauthorize
	Value  bool    `json:"value"`
	UserID string  `json:"userId"`
	Volume float64 `json:"volume"`
}

type frame struct {
	Cmd   string          `json:"cmd"`
	Evt   string          `json:"evt"`
	Nonce string          `json:"nonce"`
	Data  json.RawMessage `json:"data"`
}

// Discord keeps one connection to the Discord app and mirrors its voice state into the hub.
type Discord struct {
	hub *Hub
	dir string

	mu      sync.Mutex
	cfg     Config
	conn    net.Conn
	pending map[string]chan frame
	ready   bool
	selfID  string
	channel string // current voice channel id, "" for none

	writeMu  sync.Mutex
	switchMu sync.Mutex
	wake     chan struct{}
}

func newDiscord(hub *Hub, dir string) *Discord {
	d := &Discord{hub: hub, dir: dir, pending: map[string]chan frame{}, wake: make(chan struct{}, 1)}
	if b, err := os.ReadFile(d.configPath()); err == nil {
		_ = json.Unmarshal(b, &d.cfg)
	}
	return d
}

func (d *Discord) configPath() string { return filepath.Join(d.dir, "config.json") }

func (d *Discord) saveConfig() {
	b, _ := json.MarshalIndent(d.cfg, "", "  ")
	if err := os.WriteFile(d.configPath(), b, 0o600); err != nil {
		log.Printf("save config: %v", err)
	}
}

func (d *Discord) setStatus(status, msg string) {
	d.hub.Update(func(s *State) {
		s.Status, s.Error = status, msg
		s.ClientID = d.cfg.ClientID
		if status != "ready" {
			s.Channel, s.Members = nil, []*Member{}
		}
	})
}

// Setup takes the Client ID and Secret from the widget's settings. New values reconnect.
func (d *Discord) Setup(id, secret string) {
	d.mu.Lock()
	changed := id != d.cfg.ClientID || secret != d.cfg.ClientSecret
	if changed {
		d.cfg = Config{ClientID: id, ClientSecret: secret}
		d.saveConfig()
		if d.conn != nil {
			d.conn.Close()
		}
	}
	d.mu.Unlock()
	if changed {
		log.Printf("setup: new client id %q", id)
	}
	d.poke()
}

func (d *Discord) poke() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

func (d *Discord) sleep(t time.Duration) {
	select {
	case <-time.After(t):
	case <-d.wake:
	}
}

// Run connects, and reconnects whenever Discord closes or restarts.
func (d *Discord) Run() {
	for {
		d.mu.Lock()
		cfg := d.cfg
		d.mu.Unlock()
		if cfg.ClientID == "" || cfg.ClientSecret == "" {
			d.setStatus("needs_setup", "")
			d.sleep(time.Hour)
			continue
		}
		conn, err := dialDiscord()
		if err != nil {
			d.setStatus("no_discord", "")
			d.sleep(3 * time.Second)
			continue
		}
		err = d.session(conn)
		conn.Close()
		d.mu.Lock()
		d.conn, d.ready, d.channel = nil, false, ""
		for n, ch := range d.pending {
			close(ch)
			delete(d.pending, n)
		}
		d.mu.Unlock()
		log.Printf("session ended: %v", err)
		var authErr *authError
		if errors.As(err, &authErr) {
			d.setStatus("error", authErr.Error())
			d.sleep(time.Hour)
		} else {
			d.setStatus("no_discord", "")
			d.sleep(2 * time.Second)
		}
	}
}

type authError struct{ msg string }

func (e *authError) Error() string { return e.msg }

func (d *Discord) session(conn net.Conn) error {
	d.mu.Lock()
	d.conn = conn
	cfg := d.cfg
	d.mu.Unlock()

	readyCh := make(chan struct{})
	readErr := make(chan error, 1)
	go func() { readErr <- d.readLoop(conn, readyCh) }()

	if err := d.write(opHandshake, map[string]any{"v": 1, "client_id": cfg.ClientID}); err != nil {
		return err
	}
	select {
	case <-readyCh:
	case err := <-readErr:
		return fmt.Errorf("handshake: %w", err)
	case <-time.After(10 * time.Second):
		return errors.New("Discord did not answer the handshake")
	}

	if err := d.authenticate(); err != nil {
		return err
	}
	if err := d.subscribeGlobal(); err != nil {
		return err
	}
	return <-readErr
}

func (d *Discord) authenticate() error {
	d.mu.Lock()
	cfg := d.cfg
	d.mu.Unlock()

	token := cfg.AccessToken
	if token != "" && time.Until(cfg.Expiry) < 24*time.Hour && cfg.RefreshToken != "" {
		if err := d.exchange(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {cfg.RefreshToken}}); err != nil {
			log.Printf("refresh token: %v", err)
			token = ""
		} else {
			d.mu.Lock()
			token = d.cfg.AccessToken
			d.mu.Unlock()
		}
	}
	if token != "" {
		if data, err := d.cmd("AUTHENTICATE", map[string]any{"access_token": token}, "", 10*time.Second); err == nil {
			return d.authenticated(data)
		} else {
			log.Printf("authenticate with saved token: %v", err)
		}
	}

	// Ask in Discord. The user has 5 minutes to click Authorize.
	d.setStatus("authorizing", "")
	data, err := d.cmd("AUTHORIZE", map[string]any{"client_id": cfg.ClientID, "scopes": scopes}, "", 5*time.Minute)
	if err != nil {
		return &authError{"Discord did not authorize Crosstalk: " + err.Error()}
	}
	var auth struct{ Code string }
	_ = json.Unmarshal(data, &auth)
	if err := d.exchange(url.Values{"grant_type": {"authorization_code"}, "code": {auth.Code}, "redirect_uri": {redirectURI}}); err != nil {
		return &authError{err.Error()}
	}
	d.mu.Lock()
	token = d.cfg.AccessToken
	d.mu.Unlock()
	data, err = d.cmd("AUTHENTICATE", map[string]any{"access_token": token}, "", 10*time.Second)
	if err != nil {
		return &authError{"Discord refused the new token: " + err.Error()}
	}
	return d.authenticated(data)
}

func (d *Discord) authenticated(data json.RawMessage) error {
	var a struct {
		User struct {
			ID, Username string
			GlobalName   string `json:"global_name"`
		}
	}
	_ = json.Unmarshal(data, &a)
	name := a.User.GlobalName
	if name == "" {
		name = a.User.Username
	}
	d.mu.Lock()
	d.selfID, d.ready = a.User.ID, true
	d.mu.Unlock()
	log.Printf("authenticated as %s", name)
	d.hub.Update(func(s *State) { s.Status, s.Error, s.User, s.ClientID = "ready", "", name, d.cfg.ClientID })
	return nil
}

// exchange gets a token from Discord's OAuth2 endpoint and saves it.
func (d *Discord) exchange(form url.Values) error {
	d.mu.Lock()
	form.Set("client_id", d.cfg.ClientID)
	form.Set("client_secret", d.cfg.ClientSecret)
	d.mu.Unlock()
	res, err := (&http.Client{Timeout: 15 * time.Second}).PostForm(tokenURL(), form)
	if err != nil {
		return fmt.Errorf("could not reach discord.com: %w", err)
	}
	defer res.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if res.StatusCode != http.StatusOK {
		var e struct {
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
		}
		_ = json.Unmarshal(body, &e)
		msg := e.ErrorDescription
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		if strings.Contains(msg, "redirect") || e.Error == "invalid_client" {
			msg += " (check the Client Secret, and that http://localhost is a Redirect in your Discord app's OAuth2 page)"
		}
		return fmt.Errorf("Discord token request failed: %s", msg)
	}
	var t struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &t); err != nil || t.AccessToken == "" {
		return errors.New("Discord sent no token")
	}
	d.mu.Lock()
	d.cfg.AccessToken, d.cfg.RefreshToken = t.AccessToken, t.RefreshToken
	d.cfg.Expiry = time.Now().Add(time.Duration(t.ExpiresIn) * time.Second)
	d.saveConfig()
	d.mu.Unlock()
	return nil
}

func (d *Discord) subscribeGlobal() error {
	if data, err := d.cmd("GET_VOICE_SETTINGS", map[string]any{}, "", 10*time.Second); err == nil {
		d.applyVoiceSettings(data)
	} else {
		return err
	}
	for _, evt := range []string{"VOICE_SETTINGS_UPDATE", "VOICE_CHANNEL_SELECT"} {
		if _, err := d.cmd("SUBSCRIBE", map[string]any{}, evt, 10*time.Second); err != nil {
			return fmt.Errorf("subscribe %s: %w", evt, err)
		}
	}
	data, err := d.cmd("GET_SELECTED_VOICE_CHANNEL", map[string]any{}, "", 10*time.Second)
	if err != nil {
		return err
	}
	var ch struct{ ID string }
	_ = json.Unmarshal(data, &ch)
	go d.switchChannel(ch.ID)
	return nil
}

func (d *Discord) applyVoiceSettings(data json.RawMessage) {
	var v struct{ Mute, Deaf bool }
	if json.Unmarshal(data, &v) != nil {
		return
	}
	d.hub.Update(func(s *State) {
		s.Mute, s.Deaf = v.Mute || v.Deaf, v.Deaf
		for _, m := range s.Members {
			if m.Self {
				m.Muted, m.Deafened = s.Mute, s.Deaf
			}
		}
	})
}

type rpcVoiceState struct {
	Nick       string
	Mute       bool    // muted by you, for you
	Volume     float64 // as you hear them
	VoiceState struct {
		Mute, Deaf, Suppress bool
		SelfMute             bool `json:"self_mute"`
		SelfDeaf             bool `json:"self_deaf"`
	} `json:"voice_state"`
	User struct {
		ID, Username, Avatar string
		GlobalName           string `json:"global_name"`
	}
}

func (d *Discord) member(v rpcVoiceState, old *Member) *Member {
	name := v.Nick
	if name == "" {
		name = v.User.GlobalName
	}
	if name == "" {
		name = v.User.Username
	}
	avatar := ""
	if v.User.Avatar != "" {
		avatar = fmt.Sprintf("https://cdn.discordapp.com/avatars/%s/%s.png?size=128", v.User.ID, v.User.Avatar)
	}
	m := &Member{
		ID: v.User.ID, Name: name, Avatar: avatar, Volume: v.Volume, LocalMute: v.Mute,
		Muted:    v.VoiceState.Mute || v.VoiceState.SelfMute || v.VoiceState.Suppress,
		Deafened: v.VoiceState.Deaf || v.VoiceState.SelfDeaf,
		Self:     v.User.ID == d.selfID,
	}
	if m.Volume == 0 && !m.Self && old == nil {
		m.Volume = 100
	}
	if old != nil {
		m.Speaking = old.Speaking
	}
	return m
}

// switchChannel follows you into another voice channel, or out of voice.
func (d *Discord) switchChannel(id string) {
	d.switchMu.Lock()
	defer d.switchMu.Unlock()
	d.mu.Lock()
	old := d.channel
	d.channel = id
	d.mu.Unlock()
	if old != "" && old != id {
		for _, evt := range channelEvents {
			_, _ = d.cmd("UNSUBSCRIBE", map[string]any{"channel_id": old}, evt, 5*time.Second)
		}
	}
	if id == "" {
		d.hub.Update(func(s *State) { s.Channel, s.Members = nil, []*Member{} })
		return
	}
	data, err := d.cmd("GET_CHANNEL", map[string]any{"channel_id": id}, "", 10*time.Second)
	if err != nil {
		log.Printf("get channel: %v", err)
		return
	}
	var ch struct {
		ID, Name    string
		GuildID     string          `json:"guild_id"`
		VoiceStates []rpcVoiceState `json:"voice_states"`
	}
	_ = json.Unmarshal(data, &ch)
	server := "Direct call"
	if ch.GuildID != "" {
		server = ""
		if g, err := d.cmd("GET_GUILD", map[string]any{"guild_id": ch.GuildID}, "", 5*time.Second); err == nil {
			var guild struct{ Name string }
			_ = json.Unmarshal(g, &guild)
			server = guild.Name
		}
	}
	members := make([]*Member, 0, len(ch.VoiceStates))
	for _, v := range ch.VoiceStates {
		members = append(members, d.member(v, nil))
	}
	d.hub.Update(func(s *State) {
		s.Channel = &Channel{ID: ch.ID, Name: ch.Name, Server: server}
		s.Members = members
		for _, m := range members {
			if m.Self {
				m.Muted, m.Deafened = s.Mute, s.Deaf
			}
		}
	})
	for _, evt := range channelEvents {
		if _, err := d.cmd("SUBSCRIBE", map[string]any{"channel_id": id}, evt, 5*time.Second); err != nil {
			log.Printf("subscribe %s: %v", evt, err)
		}
	}
}

func (d *Discord) handleEvent(f frame) {
	switch f.Evt {
	case "VOICE_SETTINGS_UPDATE":
		d.applyVoiceSettings(f.Data)
	case "VOICE_CHANNEL_SELECT":
		var v struct {
			ChannelID *string `json:"channel_id"`
		}
		_ = json.Unmarshal(f.Data, &v)
		id := ""
		if v.ChannelID != nil {
			id = *v.ChannelID
		}
		go d.switchChannel(id)
	case "VOICE_STATE_CREATE", "VOICE_STATE_UPDATE":
		var v rpcVoiceState
		if json.Unmarshal(f.Data, &v) != nil || v.User.ID == "" {
			return
		}
		d.hub.Update(func(s *State) {
			for i, m := range s.Members {
				if m.ID == v.User.ID {
					n := d.member(v, m)
					if n.Self {
						n.Muted, n.Deafened = s.Mute, s.Deaf
					}
					s.Members[i] = n
					return
				}
			}
			s.Members = append(s.Members, d.member(v, nil))
		})
	case "VOICE_STATE_DELETE":
		var v rpcVoiceState
		if json.Unmarshal(f.Data, &v) != nil {
			return
		}
		d.hub.Update(func(s *State) {
			out := s.Members[:0]
			for _, m := range s.Members {
				if m.ID != v.User.ID {
					out = append(out, m)
				}
			}
			s.Members = out
		})
	case "SPEAKING_START", "SPEAKING_STOP":
		var v struct {
			UserID string `json:"user_id"`
		}
		_ = json.Unmarshal(f.Data, &v)
		speaking := f.Evt == "SPEAKING_START"
		d.hub.Update(func(s *State) {
			for _, m := range s.Members {
				if m.ID == v.UserID {
					m.Speaking = speaking
				}
			}
		})
	}
}

// Do runs an action from the widget.
func (d *Discord) Do(a Action) error {
	d.mu.Lock()
	ready := d.ready
	d.mu.Unlock()
	if a.Op == "reauthorize" {
		d.mu.Lock()
		d.cfg.AccessToken, d.cfg.RefreshToken = "", ""
		d.saveConfig()
		if d.conn != nil {
			d.conn.Close()
		}
		d.mu.Unlock()
		d.poke()
		return nil
	}
	if !ready {
		return errors.New("not connected to Discord")
	}
	t := 5 * time.Second
	var err error
	switch a.Op {
	case "mute":
		_, err = d.cmd("SET_VOICE_SETTINGS", map[string]any{"mute": a.Value}, "", t)
	case "deaf":
		_, err = d.cmd("SET_VOICE_SETTINGS", map[string]any{"deaf": a.Value}, "", t)
	case "userVolume":
		vol := max(0, min(200, a.Volume))
		_, err = d.cmd("SET_USER_VOICE_SETTINGS", map[string]any{"user_id": a.UserID, "volume": vol}, "", t)
		if err == nil {
			d.hub.Update(func(s *State) {
				for _, m := range s.Members {
					if m.ID == a.UserID {
						m.Volume = vol
					}
				}
			})
		}
	case "userMute":
		_, err = d.cmd("SET_USER_VOICE_SETTINGS", map[string]any{"user_id": a.UserID, "mute": a.Value}, "", t)
		if err == nil {
			d.hub.Update(func(s *State) {
				for _, m := range s.Members {
					if m.ID == a.UserID {
						m.LocalMute = a.Value
					}
				}
			})
		}
	case "leave":
		_, err = d.cmd("SELECT_VOICE_CHANNEL", map[string]any{"channel_id": nil}, "", t)
	default:
		err = fmt.Errorf("unknown action %q", a.Op)
	}
	return err
}

// cmd sends a command and waits for Discord's answer.
func (d *Discord) cmd(name string, args map[string]any, evt string, timeout time.Duration) (json.RawMessage, error) {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	nonce := hex.EncodeToString(b)
	ch := make(chan frame, 1)
	d.mu.Lock()
	d.pending[nonce] = ch
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		delete(d.pending, nonce)
		d.mu.Unlock()
	}()
	msg := map[string]any{"cmd": name, "args": args, "nonce": nonce}
	if evt != "" {
		msg["evt"] = evt
	}
	if err := d.write(opFrame, msg); err != nil {
		return nil, err
	}
	select {
	case f, ok := <-ch:
		if !ok {
			return nil, errors.New("connection closed")
		}
		if f.Evt == "ERROR" {
			var e struct {
				Code    int
				Message string
			}
			_ = json.Unmarshal(f.Data, &e)
			return nil, fmt.Errorf("%s (%d)", e.Message, e.Code)
		}
		return f.Data, nil
	case <-time.After(timeout):
		return nil, fmt.Errorf("%s timed out", name)
	}
}

func (d *Discord) write(op uint32, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	d.mu.Lock()
	conn := d.conn
	d.mu.Unlock()
	if conn == nil {
		return errors.New("not connected")
	}
	buf := make([]byte, 8+len(body))
	binary.LittleEndian.PutUint32(buf[0:], op)
	binary.LittleEndian.PutUint32(buf[4:], uint32(len(body)))
	copy(buf[8:], body)
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	_, err = conn.Write(buf)
	return err
}

func (d *Discord) readLoop(conn net.Conn, readyCh chan struct{}) error {
	readyOnce := sync.Once{}
	head := make([]byte, 8)
	for {
		if _, err := io.ReadFull(conn, head); err != nil {
			return err
		}
		op := binary.LittleEndian.Uint32(head[0:])
		n := binary.LittleEndian.Uint32(head[4:])
		if n > 16<<20 {
			return errors.New("frame too large")
		}
		body := make([]byte, n)
		if _, err := io.ReadFull(conn, body); err != nil {
			return err
		}
		switch op {
		case opPing:
			_ = d.write(opPong, json.RawMessage(body))
			continue
		case opClose:
			var c struct {
				Code    int
				Message string
			}
			_ = json.Unmarshal(body, &c)
			if c.Code == 4000 || strings.Contains(strings.ToLower(c.Message), "client id") {
				return &authError{"Discord rejected the Client ID: " + c.Message}
			}
			return fmt.Errorf("Discord closed the connection: %s (%d)", c.Message, c.Code)
		case opFrame:
		default:
			continue
		}
		var f frame
		if err := json.Unmarshal(body, &f); err != nil {
			continue
		}
		if f.Cmd == "DISPATCH" {
			if f.Evt == "READY" {
				readyOnce.Do(func() { close(readyCh) })
				continue
			}
			d.handleEvent(f)
			continue
		}
		d.mu.Lock()
		ch := d.pending[f.Nonce]
		d.mu.Unlock()
		if ch != nil {
			ch <- f
		}
	}
}

// tokenURL is Discord's OAuth2 token endpoint. CROSSTALK_TOKEN_URL replaces it in tests.
func tokenURL() string {
	if u := os.Getenv("CROSSTALK_TOKEN_URL"); u != "" {
		return u
	}
	return "https://discord.com/api/oauth2/token"
}
