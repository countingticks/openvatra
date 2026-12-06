// Package secret encrypts small secrets (API keys) for the current Windows user
// with DPAPI, so a copied file is useless on another account or PC.
package secret

import "errors"

// ErrUnreadable is a blob that does not decrypt for this user on this PC.
var ErrUnreadable = errors.New("secret unreadable")
