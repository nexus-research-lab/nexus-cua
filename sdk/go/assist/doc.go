// Package assist draws an agent's pointer and annotations over the desktop.
//
// It is the optional layer above the desktop runtime. Any host may use it: the
// package starts a small helper that owns no model, session, permission or
// input. A mark is never authority to act on what it points at.
package assist
