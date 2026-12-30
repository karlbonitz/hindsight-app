# Privacy policy

This is what the Hindsight app does with data. The app's Privacy & trust page shows the same, with
the real paths on your computer, and its Sync page shows exactly what the next upload will send.

## What the app reads

- **The Hindsight addon's saved data**: `WTF\Account\<account>\SavedVariables\Hindsight.lua` in your
  WoW Forever folder, once per account. It holds the addon's outbox of finished quests.
- **The addon's version**, from its `Hindsight.toc`.
- **To find WoW**: Blizzard's install path in the Windows registry and the folder paths in
  Battle.net's install list (`product.db`). Nothing else from either.

It reads nothing else: no other addon's data, no chat, no game files, no files outside these.

## What it sends, and where

Only to the Hindsight server, `https://hindsight.fragfestgaming.com`, and only while "Share my
finished quests" is on (it's asked when installing, and it's in Settings):

- **Finished quests** from the addon's outbox: quest ID and title, turned in or abandoned, how long
  it took, XP and money gained, kills and the XP they gave, deaths, group size, zone, character
  level and the quest's level, class, race and faction, items dropped for its objectives, when each
  objective moved, the quest's objectives and tags, the quests you handed in just before taking it,
  where on the map you took it and handed it in (the quest givers' spots), time on flight paths
  during it, the reward you picked, and your game's language.
- **Level times**: how long each character level took.
- **Deaths**: level, class, zone and the position on the map where it happened.
- **Dungeon and raid runs** (addon 0.8.4 and later): which bosses died and when, how long the run
  took and whether it was finished, XP, deaths, group size, and your level, class, race, faction and
  game language. Never who you were with.
- **The addon's random install ID**, which the addon made up when it was installed. It isn't linked
  to your Battle.net account or your characters.
- **The addon's key** (addon 0.5 and later), another random value the addon made up and never shares
  in game. It proves the records come from your addon, so that only you can send records as your
  install, with the app or by code from the website.
- **Records other Hindsight players on your realm asked your addon to carry** to the server, in the
  same anonymous form (only if carrying is switched on in the addon).

It never sends character, account or Battle.net names, chat, your friends list, or anything from
other addons or other files.

With sharing switched off, nothing is uploaded. The app still downloads crowd data (a request that
carries no data from you), checks for updates, and, when you uninstall, tells the server to release
this computer's claim on your install.

## What the server keeps

- **The records above**, to build the crowd data shown in the addon and on the website. They hold
  no names.
- **For each install**: its ID, when it was first seen, counts of accepted and refused records (with
  the ID of each refused one and why, so a record sent again isn't counted twice), the
  version of the app that uploads for it and whether it runs on Windows, macOS or Linux, a hash of
  the secret key that proves an upload comes from the computer that claimed it, a hash of the addon's
  key, a hash of your private stats link (never the link itself), and a salted hash of the network
  address it first came from (to limit how many new installs
  one address can make per day). Your address itself isn't stored.
- **Download counts**: how many times each file was downloaded each day, and nothing about who
  downloaded it.
- **Feedback you send** with the website's feedback form: what you write in it, until it's been
  handled, then 90 days more. Nothing else about you.
- **Backups** of the database, kept for 14 days.

The crowd data and the website's public pages show only totals across players, never one install's
records.

## Other parties

- **No analytics, no ads, no tracking**, and the app shares nothing with anyone but the Hindsight
  server.
- **Your network address** reaches the Hindsight server and its hosting provider with every request,
  as with any connection.
- **The app's window on Windows** is drawn by Microsoft Edge's engine, in an app window with its own
  profile that Hindsight removes when you uninstall. Edge's own diagnostic-data settings (Microsoft's)
  apply to it as they do to Edge. On macOS and Linux the window opens in your default browser.

## Removing your data

Uninstalling removes everything Hindsight put on your computer (it lists it all first), and can also
remove the addon and its saved data. To have your install's records removed from the server as well,
[open an issue](https://github.com/karlbonitz/hindsight-app/issues) asking for it. Don't post your
install ID publicly: a private way to send it will be arranged.

## Changes

Changes to this policy are made in this file, so its history shows every one.
