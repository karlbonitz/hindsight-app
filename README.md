# Hindsight app

The desktop half of [Hindsight](https://hindsight.fragfestgaming.com), an addon for WoW Forever that
tells you which quests are worth your time, built from what every player's quests actually looked like.

The app runs in the background. After you log out of WoW or type `/reload`, it:

- reads the Hindsight addon's saved data and uploads the quests you finished, anonymously
  (no character, account or Battle.net names), and
- downloads the latest crowd data into the addon, so it can show what everyone's quests looked like.

Its window shows what it's doing: status and activity, a preview of exactly what the next upload
sends, the WoW folders it watches, its settings, every file it reads and writes, and an uninstall
that lists everything before removing it.

**Download:** [hindsight.fragfestgaming.com](https://hindsight.fragfestgaming.com), for Windows,
macOS and Linux. The addon is there too.

## Privacy

What the app reads, sends and stores is in [PRIVACY.md](PRIVACY.md). In short: only the Hindsight
addon's own saved data is read, only anonymous quest records are sent, only to the Hindsight server,
and sharing can be switched off when installing and at any time in Settings. Crowd data keeps coming
down either way.

## Checking a download

- **Fingerprints.** The website lists the SHA-256 of every file it offers, and the app shows its own
  on its Privacy & trust page. On Windows: `Get-FileHash .\HindsightUploader.exe`. On macOS or Linux:
  `shasum -a 256 <file>`.
- **Reproducible builds.** Anyone can build the app from this repository and get the same bytes as
  the official files (see Building). The Hindsight server rebuilds every release and only offers it
  if the files match.
- **Signed updates.** The app installs an update only if its release manifest is signed with the
  Hindsight release key (Ed25519, kept offline, never on the server or in this repository) and the
  download matches the signed SHA-256. The public key is in [update.go](update.go).

## Building

With Docker, no Go install needed:

```
scripts/build.sh
```

It builds every platform into `dist/` with the same pinned Go image as the official builds, then
prints each file's SHA-256. `build.sh` lists the exact steps.

Run the tests the same way:

```
docker run --rm -v "$PWD":/src -w /src -e CGO_ENABLED=0 golang:1.27.5-alpine go test ./...
```

The tests never touch a real WoW install, the Windows registry or the Start menu.

## Code signing policy

Windows builds are to be signed through SignPath (application pending):

> Free code signing provided by [SignPath.io](https://about.signpath.io), certificate by
> [SignPath Foundation](https://signpath.org)

- Only releases built by this repository's GitHub Actions from a tagged commit are signed.
- Every signing request is approved by an approver.
- Committers and reviewers: [karlbonitz](https://github.com/karlbonitz)
- Approvers: [karlbonitz](https://github.com/karlbonitz)
- Privacy policy: [PRIVACY.md](PRIVACY.md). The app sends data to the Hindsight server, as described
  there; the install page shows it, and sharing can be switched off at install and in Settings.

## Reporting a problem

Bugs and questions: [open an issue](https://github.com/karlbonitz/hindsight-app/issues). Security
problems: see [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE).
