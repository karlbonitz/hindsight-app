# Security

If you find a security problem in the Hindsight app (for example a way to make it run code, read or
write files it shouldn't, or install an update that isn't signed with the release key), please don't
open a public issue. Report it privately with GitHub's
[Report a vulnerability](https://github.com/karlbonitz/hindsight-app/security/advisories/new) button
on the Security tab.

Things the app is built to resist, so reports about them are especially welcome:

- **Updates**: only a release manifest signed with the offline Ed25519 release key is accepted, and
  only a download that matches its signed SHA-256 is installed ([update.go](update.go)).
- **The window**: its server listens on 127.0.0.1 only, refuses other Host headers (DNS rebinding),
  and answers API calls only with the random key the window was opened with ([ui.go](ui.go)).
- **Uninstalling**: it removes only what it lists, never another program's folder
  ([install.go](install.go)).
