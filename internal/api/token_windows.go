package api

import "os"

// shareWithGroup does nothing: the installer grants its user access to the token.
func shareWithGroup(*os.File, string) error { return nil }
