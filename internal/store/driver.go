// Package store is CodeDrip's SQLite store, one file per estate profile.
// The driver is modernc.org/sqlite: pure Go, so the binary builds with CGO off.
package store

import _ "modernc.org/sqlite" // registers the "sqlite" database/sql driver
