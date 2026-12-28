package assets

import _ "embed"

// VerifiedMacOSBuild is the time-bounded GitHub metadata snapshot shipped with
// the client.  The updater may use it only when GitHub reports a transient
// availability failure; the archive is still checked against the embedded
// size and SHA-256 before it is unpacked.
//
//go:embed verified-macos-build.json
var VerifiedMacOSBuild []byte
