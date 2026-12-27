//go:build !mobile

// Package commands cmd/apps/skymail/commands/offline.go c4-app-mail
package commands

// offline turns on mail for offline visors on desktop and wasm, meaning the Outbox and the
// opening of sealed envelopes other visors relay.
const offline = true
