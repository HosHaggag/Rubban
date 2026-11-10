package updater

// embeddedPublicKeys are the Ed25519 release keys this build trusts, base64 encoded, one per line.
// `go run ./cmd/buildtool keygen` adds the key it generates between the two marker comments below
// and prints the private half for the RUBBAN_SIGNING_KEY secret.
//
// Rotation: add the new public key here, release once with the OLD private key (so every installed
// copy learns the new key), switch the secret to the new private key, and remove the old public key
// in a later release once no installation older than that first release is left. Never remove the
// only key: a build with an empty list refuses every update.
var embeddedPublicKeys = []string{
	// keygen:begin
	// keygen:end
}
