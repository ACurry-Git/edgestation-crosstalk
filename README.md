# Crosstalk

Discord voice controls for [EdgeStation](https://chainlist.github.io/edgestation/docs) on the Corsair Xeneon Edge.

- See who's in your voice call, with a ring around whoever is talking.
- Mute and deafen. Tap Mute to toggle it, or hold it while muted to talk.
- Tap a person to set their volume (0 to 200%, only for you) or mute them for yourself.
- Balance a game against Discord with one slider, through the Windows mixer.
- Get a warning when you talk while muted.
- Hold to leave the call.
- Fits every size from 1x1 to 4x2. Colors follow your EdgeStation theme, or pick Mint.

Crosstalk is not made by, affiliated with, or endorsed by Discord.

## Why there is a helper app

Discord lets only programs on the same PC control voice, through a local pipe that a widget
can't open. The small Crosstalk helper (`crosstalk-helper.exe`) opens that pipe and serves the
widget on `127.0.0.1:47615`. Nothing leaves your PC except Discord's own sign-in call to
`discord.com`. Its settings and sign-in are in `%APPDATA%\Crosstalk`, and its log is
`%APPDATA%\Crosstalk\helper.log`.

## Install

In PowerShell:

```powershell
irm https://github.com/ACurry-Git/edgestation-crosstalk/releases/latest/download/install.ps1 | iex
```

This puts the widget in EdgeStation's widgets folder, puts the helper in
`%LOCALAPPDATA%\Crosstalk`, starts it, and starts it with Windows. Windows SmartScreen may
warn about the helper the first time, because it isn't signed.

Then in EdgeStation open Settings → Widgets → Installed → Rescan, and add Crosstalk to a page.

To remove everything, run `uninstall.ps1` from this repository.

## Link your own Discord app (once)

Discord's voice API works for apps you make yourself, so each user makes a free one:

1. Open the [Discord Developer Portal](https://discord.com/developers/applications) and click
   **New Application**. Name it anything, such as Crosstalk.
2. On its **OAuth2** page, copy the **Client ID**. Click **Reset Secret** and copy the
   **Client Secret**.
3. On the same page, under **Redirects**, add `http://localhost` and save.
4. In EdgeStation, open the Crosstalk widget's settings and paste both values.
5. Discord asks whether to authorize your app. Click **Authorize**.

Only one app at a time can change Discord's voice settings. If another controller (such as a
Stream Deck plugin) holds that, close it.

## Develop

```sh
npm install
npm run build      # dist/main.js
npm run check      # type check
cd helper && go build .   # the helper; GOOS=windows for the .exe
```

Releases: raise `version` in `manifest.json` and push to `main`. The workflow builds the widget
and the helper and publishes release `v<version>` with `widget.zip`, `manifest.json`,
`crosstalk-helper.exe` and `install.ps1`.
