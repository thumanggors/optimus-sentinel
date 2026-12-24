package platform

import "bytes"

// Seal returns the secret unchanged. On Linux a secret is protected only by the
// permissions of the file that holds it (0600, owned by root): a key kept on the
// same machine would add nothing.
func Seal(plain []byte) ([]byte, error) { return bytes.Clone(plain), nil }

// Unseal reverses Seal.
func Unseal(sealed []byte) ([]byte, error) { return bytes.Clone(sealed), nil }
