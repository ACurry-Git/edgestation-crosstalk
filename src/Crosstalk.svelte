<script lang="ts">
	import type { AudioApp, WidgetApi } from '@edgestation/sdk';
	import { onMount } from 'svelte';
	import { cells, colorOf, poll, post, type Action, type Member, type VoiceState } from './helper.ts';

	let props: { api: WidgetApi } = $props();
	// `api` does not change. A changed setting mounts the widget again.
	// svelte-ignore state_referenced_locally
	const { api } = props;
	const clientId = String(api.settings.clientId ?? '').trim();
	const clientSecret = String(api.settings.clientSecret ?? '').trim();
	const theme = api.settings.colors === 'mint' ? 'mint' : 'blue';
	const game = String(api.settings.game ?? '');
	const btnLayout = String(api.settings.btnLayout ?? '');

	/** The helper's last answer. `null` until it first answers. */
	let vs = $state<VoiceState | null>(null);
	/** `false` while the helper doesn't answer. */
	let helperUp = $state<boolean | null>(null);
	let flash = $state('');

	// ---- Size: pick a layout from the grid cells the widget covers.
	let root: HTMLDivElement;
	let size = $state({ cols: 2, rows: 2 });
	type Layout = 'tiny' | 'tall' | 'strip2' | 'strip' | 'square' | 'full';
	const layout = $derived.by<Layout>(() => {
		const { cols, rows } = size;
		if (cols === 1) return rows === 1 ? 'tiny' : 'tall';
		if (rows === 1) return cols === 2 ? 'strip2' : 'strip';
		return cols === 2 ? 'square' : 'full';
	});
	/** Columns of the people grid. */
	const peopleCols = $derived(layout === 'strip2' || ((layout === 'strip' || layout === 'full') && size.cols >= 4) ? 3 : 2);

	// ---- Talking to the helper.
	let alive = true;
	let setupSent = '';
	const wait = (ms: number) => new Promise<void>((r) => api.after(ms, r));

	async function loop() {
		let version = -1;
		while (alive) {
			try {
				const s = await poll(api, version);
				version = s.version;
				vs = s;
				helperUp = true;
				sendSetup(s);
			} catch {
				if (!alive) return;
				helperUp = false;
				version = -1;
				await wait(2000);
			}
		}
	}

	/** Gives the helper the Client ID and Secret from this widget's settings. */
	function sendSetup(s: VoiceState) {
		if (!clientId || !clientSecret) return;
		const key = clientId + '\n' + clientSecret;
		if (setupSent === key || (s.clientId === clientId && s.status !== 'needs_setup')) return;
		setupSent = key;
		post(api, '/setup', { clientId, clientSecret }).catch(() => (setupSent = ''));
	}

	async function act(a: Action) {
		// Show the change at once. The helper's next answer confirms it.
		if (vs && (a.op === 'mute' || a.op === 'deaf')) {
			if (a.op === 'mute') vs.mute = a.value;
			else {
				vs.deaf = a.value;
				if (a.value) vs.mute = true;
			}
		}
		try {
			await post(api, '/action', a);
		} catch (e) {
			flash = e instanceof Error ? e.message : String(e);
			api.after(3000, () => (flash = ''));
		}
	}

	// ---- Mute: tap to toggle, hold while muted to talk.
	let holdTimer: ReturnType<typeof setTimeout> | undefined;
	let pressed = false;
	let holding = $state(false);
	function muteDown() {
		pressed = true;
		clearTimeout(holdTimer);
		holdTimer = setTimeout(() => {
			if (pressed && vs?.mute && !vs.deaf) {
				holding = true;
				act({ op: 'mute', value: false });
			}
		}, 300);
	}
	function muteUp() {
		clearTimeout(holdTimer);
		if (!pressed) return;
		pressed = false;
		if (holding) {
			holding = false;
			act({ op: 'mute', value: true });
		} else if (vs) act({ op: 'mute', value: !vs.mute });
	}
	function muteCancel() {
		clearTimeout(holdTimer);
		pressed = false;
		if (holding) {
			holding = false;
			act({ op: 'mute', value: true });
		}
	}

	// ---- Leave: hold for 0.8 s.
	let leaveTimer: ReturnType<typeof setTimeout> | undefined;
	let arming = $state(false);
	function leaveDown() {
		arming = true;
		leaveTimer = setTimeout(() => {
			arming = false;
			act({ op: 'leave' });
		}, 800);
	}
	function leaveUp() {
		clearTimeout(leaveTimer);
		arming = false;
	}

	// ---- People and per-person volume.
	const members = $derived(vs?.members ?? []);

	// ---- How many people fit, and who gets a place when not everyone does.
	/** The size of the area the people list may fill. */
	let boxH = $state(0);
	let boxW = $state(0);
	/** Goes up each second, so people who stopped talking a moment ago keep their place a bit. */
	let tick = $state(0);
	const lastSpoke = new Map<string, number>();
	$effect(() => {
		const now = Date.now();
		for (const m of members) if (m.speaking) lastSpoke.set(m.id, now);
	});
	/** How many tiles of `tile` px, `gap` apart, fit in `cols` columns of the list area. */
	function capacity(cols: number, tile: number, gap: number) {
		if (!boxH) return 6;
		return cols * Math.max(1, Math.floor((boxH + gap) / (tile + gap)));
	}
	/**
	 * The people to show in `cap` places, in call order. When not all fit, the last place says
	 * "+N more", and whoever is talking, or talked in the last 4 seconds, is never left out.
	 */
	function visible(cap: number): { list: Member[]; more: number } {
		void tick;
		if (members.length <= cap) return { list: members, more: 0 };
		const slots = Math.max(1, cap - 1);
		const now = Date.now();
		const active = (m: Member) => (m.speaking && !m.localMute) || now - (lastSpoke.get(m.id) ?? 0) < 4000;
		const chosen = new Set<string>();
		for (const m of members) if (active(m) && chosen.size < slots) chosen.add(m.id);
		for (const m of members) if (!chosen.has(m.id) && chosen.size < slots) chosen.add(m.id);
		const list = members.filter((m) => chosen.has(m.id));
		return { list, more: members.length - list.length };
	}
	const talking = $derived(members.filter((m) => m.speaking && !m.localMute).length);
	let selectedId = $state('');
	let volumeOpen = $state(false);
	const others = $derived(members.filter((m) => !m.self));
	const selected = $derived(others.find((m) => m.id === selectedId) ?? (layout === 'full' ? others[0] : undefined));
	let closeTimer: ReturnType<typeof setTimeout> | undefined;
	function pick(m: Member) {
		if (m.self) return;
		selectedId = m.id;
		volumeOpen = true;
		bumpClose();
	}
	function bumpClose() {
		clearTimeout(closeTimer);
		if (layout !== 'full') closeTimer = setTimeout(() => (volumeOpen = false), 6000);
	}
	let volTimer: ReturnType<typeof setTimeout> | undefined;
	function setVolume(m: Member, v: number) {
		m.volume = v;
		bumpClose();
		clearTimeout(volTimer);
		volTimer = setTimeout(() => act({ op: 'userVolume', userId: m.id, volume: v }), 80);
	}
	const showVolume = $derived(!!selected && (layout === 'full' || volumeOpen) && layout !== 'tiny' && layout !== 'strip2');

	function statusOf(m: Member) {
		if (m.localMute) return 'Muted for you';
		if (m.self) return vs?.deaf ? 'Deafened' : vs?.mute ? 'Muted' : 'Mic on';
		if (m.deafened) return 'Deafened';
		if (m.muted) return 'Muted';
		if (m.speaking) return 'Talking';
		return m.volume !== 100 ? `Volume ${Math.round(m.volume)}%` : 'Connected';
	}

	// ---- Game vs Discord balance, through the Windows mixer.
	let discordApp = $state<AudioApp | null>(null);
	let gameApp = $state<AudioApp | null>(null);
	let balance = $state(50);
	let dragging = false;
	async function readMixer() {
		const m = await api.audio.mixer();
		discordApp = m.apps.find((a) => /discord/i.test(a.program ?? a.name)) ?? null;
		gameApp = game ? (m.apps.find((a) => a.program === game) ?? null) : null;
		if (dragging) return;
		if (discordApp && discordApp.volume < 0.999) balance = Math.round(discordApp.volume * 50);
		else if (gameApp && gameApp.volume < 0.999) balance = Math.round(100 - gameApp.volume * 50);
		else balance = 50;
	}
	function setBalance(p: number) {
		balance = p;
		const d = p >= 50 ? 1 : p / 50;
		const g = p <= 50 ? 1 : (100 - p) / 50;
		if (discordApp) api.audio.setVolume(discordApp.id, d);
		if (gameApp) api.audio.setVolume(gameApp.id, g);
	}
	const balanceHint = $derived(!game ? 'Pick a game in settings' : !gameApp ? 'Game not running' : !discordApp ? 'Discord not playing sound' : '');

	// ---- "You're talking while muted": the mic level, while Discord still listens.
	let warn = $state(false);
	$effect(() => {
		if (!vs || !vs.mute || vs.deaf || holding) {
			warn = false;
			return;
		}
		let loudSince = 0;
		let lastLoud = 0;
		try {
			return api.audio.onLevels((l) => {
				const now = performance.now();
				if (l.input > 0.08) {
					if (!loudSince) loudSince = now;
					lastLoud = now;
					if (now - loudSince > 300) warn = true;
				} else if (now - lastLoud > 1500) {
					loudSince = 0;
					warn = false;
				}
			});
		} catch {
			return;
		}
	});

	onMount(() => {
		const ro = new ResizeObserver(([e]) => {
			const { width, height } = e.contentRect;
			size = cells(width, height);
		});
		ro.observe(root);
		api.every(1000, () => tick++);
		loop();
		readMixer().catch(() => {});
		const stop = api.audio.onChange(() => readMixer().catch(() => {}));
		return () => {
			alive = false;
			ro.disconnect();
			stop();
			for (const t of [holdTimer, leaveTimer, closeTimer, volTimer]) clearTimeout(t);
		};
	});

	const ready = $derived(helperUp === true && vs?.status === 'ready');
	const inCall = $derived(ready && !!vs?.channel);
</script>

{#snippet micIcon(off: boolean, s: number)}
	<svg width={s} height={s} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true">
		<rect x="9" y="3" width="6" height="11" rx="3" /><path d="M5 11a7 7 0 0 0 14 0M12 18v3" />{#if off}<path d="M4 4l16 16" />{/if}
	</svg>
{/snippet}

{#snippet headIcon(off: boolean, s: number)}
	<svg width={s} height={s} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true">
		<path d="M4 15v-3a8 8 0 0 1 16 0v3" /><rect x="3" y="14" width="4" height="6" rx="1.5" /><rect x="17" y="14" width="4" height="6" rx="1.5" />{#if off}<path d="M4 4l16 16" />{/if}
	</svg>
{/snippet}

{#snippet face(m: Member, s: number)}
	<span class="ring" class:on={m.speaking && !m.localMute && !vs?.deaf}>
		<span class="face" style="width:{s}px;height:{s}px;background:{colorOf(m.id)};font-size:{Math.round(s * 0.42)}px">
			{m.name.slice(0, 1).toUpperCase()}
			{#if m.avatar}<img src={m.avatar} alt="" onerror={(e) => ((e.currentTarget as HTMLElement).style.display = 'none')} />{/if}
		</span>
	</span>
{/snippet}

{#snippet header(sub: boolean, pill: boolean, fs: number)}
	<div class="head">
		<div class="titles">
			{#if sub}<span class="sub">{vs?.channel?.server || 'Voice'}</span>{/if}
			<span class="title" style="font-size:{fs}px">{vs?.channel?.name ?? 'Not in voice'}</span>
		</div>
		{#if pill && inCall}<span class="pill"><span class="dot"></span>{talking} talking · {members.length} in call</span>{/if}
	</div>
{/snippet}

{#snippet people(cols: number, s: number, fs: number, names: boolean)}
	{#if !inCall}
		<div class="empty">Join a voice channel in Discord to see who's there.</div>
	{:else if names}
		{@const list = layout === 'tall'}
		{@const v = visible(capacity(cols, list ? s + 24 : s + 32, list ? 4 : 10))}
		<div class="pbox" bind:clientHeight={boxH} bind:clientWidth={boxW}>
		<div class="grid" style="grid-template-columns:repeat({cols},minmax(0,1fr))">
			{#each v.list as m (m.id)}
				<button class="person" class:sel={selected?.id === m.id && showVolume} onclick={() => pick(m)} aria-label={m.self ? m.name : `${m.name}: set volume`}>
					{@render face(m, s)}
					<span class="who"><span class="name" style="font-size:{fs}px">{m.self ? `${m.name} (you)` : m.name}</span><span class="state" class:talk={m.speaking && !m.localMute} style="font-size:{fs - 4}px">{statusOf(m)}</span></span>
				</button>
			{/each}
			{#if v.more > 0}<div class="person more" style="font-size:{fs}px">+{v.more} more</div>{/if}
		</div>
		</div>
	{:else}
		{@const fc = boxW ? Math.max(1, Math.floor((boxW + 6) / (s + 18))) : cols}
		{@const v = visible(capacity(fc, s + 12, 6))}
		<div class="pbox" bind:clientHeight={boxH} bind:clientWidth={boxW}>
		<div class="grid faces" style="grid-template-columns:repeat({fc},minmax(0,1fr))">
			{#each v.list as m (m.id)}<button class="bare" onclick={() => pick(m)} aria-label={m.name}>{@render face(m, s)}</button>{/each}
			{#if v.more > 0}<span class="morebadge" style="width:{s + 12}px;height:{s + 12}px">+{v.more}</span>{/if}
		</div>
		</div>
	{/if}
{/snippet}

{#snippet muteBtn(h: number, vertical: boolean, fs: number, icon: number)}
	<button
		class="big"
		class:off={vs?.mute && !holding}
		class:vertical
		style={h ? `height:${h}px` : ''}
		onpointerdown={muteDown}
		onpointerup={muteUp}
		onpointerleave={muteCancel}
		onpointercancel={muteCancel}
		oncontextmenu={(e) => e.preventDefault()}
		aria-pressed={vs?.mute}
	>
		{@render micIcon(!!vs?.mute && !holding, icon)}
		<span class="lbl"><span style="font-size:{fs}px">{holding ? 'Talking' : vs?.mute ? 'Muted' : 'Mic on'}</span><span class="hint">{vs?.mute ? 'Hold to talk' : 'Tap to mute'}</span></span>
	</button>
{/snippet}

{#snippet deafBtn(h: number, vertical: boolean, fs: number, icon: number)}
	<button class="big" class:off={vs?.deaf} class:vertical style={h ? `height:${h}px` : ''} onclick={() => vs && act({ op: 'deaf', value: !vs.deaf })} aria-pressed={vs?.deaf}>
		{@render headIcon(!!vs?.deaf, icon)}
		<span class="lbl"><span style="font-size:{fs}px">{vs?.deaf ? 'Deafened' : 'Sound on'}</span><span class="hint">{vs?.deaf ? 'Tap to hear' : 'Tap to deafen'}</span></span>
	</button>
{/snippet}

{#snippet balanceBox(note: boolean)}
	<div class="box balance">
		<div class="row3"><span>Game</span><b>Balance</b><span>Discord</span></div>
		<input type="range" min="0" max="100" value={balance} disabled={!gameApp && !discordApp} aria-label="Game versus Discord balance" onpointerdown={() => (dragging = true)} onpointerup={() => (dragging = false)} oninput={(e) => setBalance(+e.currentTarget.value)} />
		{#if note && balanceHint}<span class="hint">{balanceHint}</span>{/if}
	</div>
{/snippet}

{#snippet leaveBtn(h: number)}
	<button class="leave" class:arming style={h ? `height:${h}px` : ''} disabled={!inCall} onpointerdown={leaveDown} onpointerup={leaveUp} onpointerleave={leaveUp} onpointercancel={leaveUp} oncontextmenu={(e) => e.preventDefault()}>
		<span>Hold to leave</span>
	</button>
{/snippet}

{#snippet volumeBar()}
	{#if selected}
		<div class="box volume" class:overlay={layout !== 'full'}>
			<span class="vname">{selected.name}</span>
			<span class="hint">only you</span>
			<input type="range" min="0" max="200" value={selected.volume} aria-label="Volume for {selected.name}" oninput={(e) => setVolume(selected, +e.currentTarget.value)} />
			<span class="vval">{Math.round(selected.volume)}%</span>
			<button class="small" onclick={() => act({ op: 'userMute', userId: selected.id, value: !selected.localMute })}>{selected.localMute ? 'Unmute' : 'Mute for me'}</button>
			{#if layout !== 'full'}<button class="small x" aria-label="Close" onclick={() => (volumeOpen = false)}>✕</button>{/if}
		</div>
	{/if}
{/snippet}

<div class="ct {theme} {layout}" bind:this={root}>
	{#if !ready}
		<div class="status">
			{#if helperUp === null}
				<span class="hint">Connecting…</span>
			{:else if helperUp === false}
				<b>Start the Crosstalk helper</b>
				<span>Crosstalk needs its small helper app running on this PC. The install script sets it to start with Windows.</span>
			{:else if vs?.status === 'needs_setup' || (!clientId && vs?.status !== 'no_discord')}
				<b>Link your Discord app</b>
				<span>Paste your Discord app's Client ID and Client Secret into this widget's settings.</span>
			{:else if vs?.status === 'no_discord'}
				<b>Open Discord</b>
				<span>Start the Discord desktop app on this PC.</span>
			{:else if vs?.status === 'authorizing'}
				<b>Check Discord</b>
				<span>Click Authorize in the window Discord just opened.</span>
			{:else}
				<b>Couldn't connect</b>
				<span>{vs?.error}</span>
				<button class="small" onclick={() => act({ op: 'reauthorize' })}>Try again</button>
			{/if}
		</div>
	{:else if layout === 'tiny'}
		<div class="col fill">
			<div class="head">
				<span class="title" style="font-size:18px">{vs?.channel?.name ?? 'Not in voice'}</span>
				{#if inCall}<span class="stack">{#each visible(4).list.slice(0, 4) as m (m.id)}{@render face(m, 26)}{/each}</span>{/if}
			</div>
			<div class="row fill">{@render muteBtn(0, true, 19, 44)}{@render deafBtn(0, true, 19, 44)}</div>
		</div>
	{:else if layout === 'strip2'}
		<div class="col fill">
			{@render header(false, false, 20)}
			{#if inCall}<span class="pill"><span class="dot"></span>{talking} talking · {members.length} in call</span>{/if}
			{@render people(3, 44, 15, false)}
		</div>
		<div class="col side" style="width:250px">{@render muteBtn(0, false, 19, 34)}{@render deafBtn(0, false, 19, 34)}</div>
	{:else if layout === 'strip'}
		<div class="col fill">{@render header(size.cols >= 4, true, size.cols >= 4 ? 22 : 20)}{@render people(peopleCols, size.cols >= 4 ? 38 : 34, 16, true)}</div>
		<div class="col side" style="width:{size.cols >= 4 ? 360 : 330}px">
			<div class="row" style="height:150px">{@render muteBtn(150, true, 19, 34)}{@render deafBtn(150, true, 19, 34)}</div>
			<div class="row fill">{@render balanceBox(false)}<div class="lw" style="width:120px">{@render leaveBtn(0)}</div></div>
		</div>
	{:else if layout === 'tall'}
		<div class="col fill">
			{@render header(true, false, 22)}
			{#if inCall}<span class="pill"><span class="dot"></span>{talking} talking · {members.length} in call</span>{/if}
			<div class="fill list">{@render people(1, 40, 17, true)}</div>
			<div class="row" style="height:120px">{@render muteBtn(120, true, 17, 34)}{@render deafBtn(120, true, 17, 34)}</div>
		</div>
	{:else if layout === 'square'}
		<div class="col fill">
			{@render header(true, true, 24)}
			<div class="fill">{@render people(2, 44, 17, true)}</div>
			<div class="row" style="height:96px">{@render muteBtn(96, false, 19, 34)}{@render deafBtn(96, false, 19, 34)}</div>
			<div class="row">{@render balanceBox(true)}<div class="lw" style="width:130px">{@render leaveBtn(0)}</div></div>
		</div>
	{:else if btnLayout === 'a'}
		<div class="col fill">
			{@render header(true, true, 26)}
			<div class="fill">{@render people(peopleCols, 52, 18, true)}</div>
			{#if showVolume}{@render volumeBar()}{/if}
		</div>
		<div class="col side" style="width:{size.cols >= 4 ? 360 : 330}px">
			{#if warn}<div class="warn" role="status">You're talking while muted. Hold Mute to talk.</div>{/if}
			<div class="row" style="height:150px">{@render muteBtn(150, true, 19, 34)}{@render deafBtn(150, true, 19, 34)}</div>
			{@render balanceBox(true)}
			<div class="lw" style="margin-top:auto">{@render leaveBtn(56)}</div>
		</div>
	{:else if btnLayout === 'b'}
		<div class="col fill">
			{@render header(true, true, 26)}
			<div class="fill">{@render people(size.cols >= 4 ? 4 : 3, 52, 18, true)}</div>
			{#if showVolume}{@render volumeBar()}{/if}
			<div class="row" style="height:96px">
				<div class="row" style="width:{size.cols >= 4 ? 592 : 592}px;flex:0 0 auto">{@render muteBtn(96, false, 19, 34)}{@render deafBtn(96, false, 19, 34)}</div>
				{@render balanceBox(true)}
				<div class="lw" style="width:130px">{@render leaveBtn(0)}</div>
			</div>
		</div>
	{:else}
		<div class="col fill">
			{@render header(true, true, 26)}
			<div class="fill">{@render people(peopleCols, 52, 18, true)}</div>
			{#if showVolume}{@render volumeBar()}{/if}
		</div>
		<div class="col side" style="width:{size.cols >= 4 ? 320 : 300}px">
			{#if warn}<div class="warn" role="status">You're talking while muted. Hold Mute to talk.</div>{/if}
			{@render muteBtn(warn ? 120 : 150, false, 21, 36)}
			{@render deafBtn(warn ? 120 : 150, false, 21, 36)}
			{@render balanceBox(true)}
			{@render leaveBtn(56)}
		</div>
	{/if}
	{#if ready && layout !== 'full' && showVolume}{@render volumeBar()}{/if}
	{#if ready && warn && layout !== 'full'}<div class="warn toast" role="status">Talking while muted</div>{/if}
	{#if flash}<div class="flash" role="alert">{flash}</div>{/if}
</div>

<style>
	.ct {
		--r: calc(var(--radius, 0.75rem) * 1.4);
		position: relative;
		box-sizing: border-box;
		width: 100%;
		height: 100%;
		padding: 16px;
		display: flex;
		gap: 14px;
		overflow: hidden;
		color: var(--ct-text);
		font-family: inherit;
		user-select: none;
		-webkit-user-select: none;
	}
	/* Match EdgeStation: its accent for everything that is on, talking or muted. */
	.blue {
		--ct-text: var(--card-foreground, var(--foreground, #fafafa));
		--ct-dim: var(--muted-foreground, #a1a1a1);
		--ct-accent: var(--primary, #62a2ff);
		--ct-on-accent: var(--primary-foreground, #0a1629);
		--ct-off: var(--ct-accent);
		--ct-on-off: var(--ct-on-accent);
		--ct-surface: color-mix(in oklab, var(--ct-text) 6%, transparent);
		--ct-surface2: color-mix(in oklab, var(--ct-text) 11%, transparent);
		--ct-leave-bg: color-mix(in oklab, var(--ct-accent) 16%, transparent);
		--ct-leave-fg: color-mix(in oklab, var(--ct-accent) 65%, var(--ct-text));
		--ct-leave-line: color-mix(in oklab, var(--ct-accent) 40%, transparent);
	}
	.mint {
		--ct-text: #e8eaed;
		--ct-dim: #9aa1aa;
		--ct-accent: #3ddc97;
		--ct-on-accent: #06130d;
		--ct-off: #ff8a3d;
		--ct-on-off: #1a0e05;
		--ct-surface: rgb(255 255 255 / 6%);
		--ct-surface2: rgb(255 255 255 / 11%);
		--ct-leave-bg: #2a1717;
		--ct-leave-fg: #ff8f8f;
		--ct-leave-line: #5a2a2a;
	}
	button {
		font: inherit;
		color: inherit;
		cursor: pointer;
		touch-action: manipulation;
	}
	.col {
		display: flex;
		flex-direction: column;
		gap: 12px;
		min-width: 0;
		min-height: 0;
	}
	.row {
		display: flex;
		gap: 10px;
		min-width: 0;
	}
	.fill {
		flex: 1 1 auto;
		min-height: 0;
		min-width: 0;
	}
	.side {
		flex: 0 0 auto;
	}
	.side > :global(.big) {
		flex: 1 1 0;
	}
	.head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 10px;
		min-width: 0;
	}
	.titles {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}
	.sub {
		font-size: 13px;
		color: var(--ct-dim);
		text-transform: uppercase;
		letter-spacing: 0.04em;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.title {
		font-weight: 650;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.pill {
		display: inline-flex;
		align-self: flex-start;
		align-items: center;
		gap: 8px;
		padding: 6px 12px;
		border-radius: 999px;
		background: var(--ct-surface);
		font-size: 13px;
		color: var(--ct-dim);
		white-space: nowrap;
	}
	.dot {
		width: 8px;
		height: 8px;
		border-radius: 50%;
		background: var(--ct-accent);
	}
	.empty {
		color: var(--ct-dim);
		font-size: 15px;
		padding: 8px 2px;
	}
	.grid {
		display: grid;
		gap: 10px;
		align-content: start;
	}
	.pbox {
		flex: 1 1 auto;
		min-height: 0;
		overflow: hidden;
	}
	.fill > .pbox {
		height: 100%;
	}
	.list {
		overflow: hidden;
	}
	.list .grid {
		gap: 4px;
	}
	.faces {
		justify-items: start;
		gap: 6px;
	}
	.person {
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 8px 10px;
		border-radius: var(--r);
		border: 2px solid transparent;
		background: var(--ct-surface);
		text-align: left;
		min-width: 0;
	}
	.list .person {
		background: transparent;
		padding: 4px 2px;
	}
	.person.sel {
		border-color: color-mix(in oklab, var(--ct-text) 30%, transparent);
		background: var(--ct-surface2);
	}
	.person.more {
		justify-content: center;
		color: var(--ct-dim);
	}
	.bare {
		background: none;
		border: none;
		padding: 0;
	}
	.who {
		display: flex;
		flex-direction: column;
		gap: 2px;
		min-width: 0;
	}
	.name {
		font-weight: 600;
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.state {
		color: var(--ct-dim);
		white-space: nowrap;
	}
	.state.talk {
		color: var(--ct-accent);
	}
	.ring {
		flex: 0 0 auto;
		display: inline-flex;
		padding: 3px;
		border-radius: 50%;
		border: 3px solid transparent;
		transition: border-color 0.12s;
	}
	.ring.on {
		border-color: var(--ct-accent);
	}
	.face {
		position: relative;
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border-radius: 50%;
		overflow: hidden;
		font-weight: 650;
		color: #0b0c0e;
	}
	.face img {
		position: absolute;
		inset: 0;
		width: 100%;
		height: 100%;
		object-fit: cover;
	}
	.stack {
		display: flex;
	}
	.stack > :global(.ring) {
		margin-left: -10px;
	}
	.morebadge {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		border-radius: 50%;
		background: var(--ct-surface2);
		color: var(--ct-dim);
		font-size: 14px;
	}
	.big {
		flex: 1 1 0;
		min-width: 0;
		display: flex;
		align-items: center;
		justify-content: center;
		gap: 14px;
		padding: 0 14px;
		border: none;
		border-radius: calc(var(--r) * 1.3);
		background: var(--ct-surface2);
		color: var(--ct-text);
		transition: background 0.12s;
	}
	.big.vertical {
		flex-direction: column;
		gap: 8px;
		text-align: center;
	}
	.big.off {
		background: var(--ct-off);
		color: var(--ct-on-off);
	}
	.big:active {
		filter: brightness(1.1);
	}
	.lbl {
		display: flex;
		flex-direction: column;
		align-items: center;
		gap: 2px;
		font-weight: 600;
		min-width: 0;
		text-align: center;
	}
	.hint {
		font-size: 13px;
		font-weight: 400;
		opacity: 0.8;
		color: inherit;
	}
	.box {
		background: var(--ct-surface);
		border-radius: var(--r);
		padding: 12px 14px;
	}
	.lw {
		display: flex;
	}
	.lw > .leave,
	.row > .balance {
		flex: 1 1 auto;
	}
	.balance {
		flex: 0 0 auto;
		display: flex;
		flex-direction: column;
		justify-content: center;
		gap: 4px;
		min-width: 0;
	}
	.balance .hint {
		color: var(--ct-dim);
	}
	.row3 {
		display: flex;
		justify-content: space-between;
		font-size: 13px;
		color: var(--ct-dim);
	}
	.row3 b {
		color: var(--ct-text);
		font-weight: 600;
	}
	input[type='range'] {
		width: 100%;
		min-width: 0;
		height: 30px;
		accent-color: var(--ct-accent);
	}
	.leave {
		position: relative;
		flex: 0 0 auto;
		overflow: hidden;
		border-radius: var(--r);
		border: 1px solid var(--ct-leave-line);
		background: var(--ct-leave-bg);
		color: var(--ct-leave-fg);
		font-weight: 600;
		font-size: 15px;
	}
	.leave::after {
		content: '';
		position: absolute;
		inset: 0;
		background: var(--ct-leave-line);
		transform: scaleX(0);
		transform-origin: left;
	}
	.leave.arming::after {
		transform: scaleX(1);
		transition: transform 0.8s linear;
	}
	.leave span {
		position: relative;
		z-index: 1;
	}
	.leave:disabled {
		opacity: 0.4;
	}
	.volume {
		display: flex;
		align-items: center;
		gap: 12px;
		padding: 8px 12px;
	}
	.volume.overlay {
		position: absolute;
		left: 16px;
		right: 16px;
		bottom: 16px;
		z-index: 2;
		flex-wrap: wrap;
		background: color-mix(in oklab, var(--card, #171717) 92%, var(--ct-text));
		box-shadow: 0 8px 24px rgb(0 0 0 / 40%);
	}
	.volume input {
		flex: 1 1 120px;
	}
	.vname {
		font-weight: 600;
		white-space: nowrap;
	}
	.volume .hint {
		color: var(--ct-dim);
		white-space: nowrap;
	}
	.vval {
		font-weight: 650;
		width: 52px;
		text-align: right;
	}
	.small {
		height: 40px;
		padding: 0 14px;
		border-radius: var(--r);
		border: 1px solid color-mix(in oklab, var(--ct-text) 20%, transparent);
		background: transparent;
		white-space: nowrap;
	}
	.small.x {
		width: 40px;
		padding: 0;
	}
	.warn {
		padding: 10px 12px;
		border-radius: var(--r);
		background: color-mix(in oklab, var(--ct-off) 22%, transparent);
		color: var(--ct-text);
		font-size: 14px;
		font-weight: 600;
	}
	.toast {
		position: absolute;
		top: 10px;
		left: 50%;
		transform: translateX(-50%);
		z-index: 3;
		white-space: nowrap;
		background: var(--ct-off);
		color: var(--ct-on-off);
	}
	.flash {
		position: absolute;
		left: 16px;
		right: 16px;
		top: 16px;
		z-index: 4;
		padding: 10px 12px;
		border-radius: var(--r);
		background: color-mix(in oklab, var(--destructive, #ff6467) 85%, black);
		color: white;
		font-size: 14px;
	}
	.status {
		flex: 1 1 auto;
		display: flex;
		flex-direction: column;
		align-items: center;
		justify-content: center;
		gap: 8px;
		text-align: center;
		font-size: 15px;
		color: var(--ct-dim);
		padding: 0 8px;
	}
	.status b {
		font-size: 19px;
		color: var(--ct-text);
	}
</style>
