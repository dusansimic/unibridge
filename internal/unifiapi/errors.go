// SPDX-License-Identifier: BSD-2-Clause

package unifiapi

import "errors"

// The kinds of an Error.
var (
	ErrConnect      = errors.New("cannot connect to the console")
	ErrUntrusted    = errors.New("the certificate of the console is not trusted and no fingerprint is set")
	ErrFingerprint  = errors.New("the certificate of the console does not have the configured fingerprint")
	ErrKeyRefused   = errors.New("the console refused the API key")
	ErrBusy         = errors.New("the console cannot answer now, try again later")
	ErrSiteNotFound = errors.New("the console does not have this site")
	ErrNotConsole   = errors.New("this is not a UniFi OS console with the UniFi Network application")
	ErrAPI          = errors.New("the UniFi API returned an error")
	ErrTooLarge     = errors.New("the answer of the console is too large")
	ErrDevice       = errors.New("UniFi has no adopted device with the MAC address of this unit")
	ErrNotStored    = errors.New("UniFi did not store what unibridge sent")
	ErrNoAnswer     = errors.New("no usable answer from the console, so the change can be made or not")
)

// Error is a problem with the console or with the connection to it. Its text is for an admin: it has no key, no header
// and no response body.
type Error struct {
	Kind   error // one of the Err values
	detail string
}

func (e *Error) Error() string {
	if e.detail == "" {
		return e.Kind.Error()
	}
	return e.Kind.Error() + ": " + e.detail
}

func (e *Error) Unwrap() error { return e.Kind }
