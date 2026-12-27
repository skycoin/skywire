// Package appserver pkg/app/appserver/notify.go c2-vis-appsvc
//
// Apps decide whether to notify and the visor decides where it lands. This file holds only
// wire types, because the package must build for js/wasm and TinyGo.
package appserver

// NotifyReq is one user-facing notification from an app. All fields are strings so it
// gob-encodes on reflection and TinyGo codecs without gob.Register.
type NotifyReq struct {
	// App is the publishing app's name. The visor overwrites it from the proc's identity, so
	// an app cannot publish under another's name.
	App string
	// Title is the bold heading.
	Title string
	// Body is the message text. Frequently UNTRUSTED — a peer's chat message —
	// so it is never logged and never interpolated into anything executable.
	Body string
	// Tag groups related notifications so a sink can replace rather than stack them. Empty
	// means no coalescing, and pkg/osnotify ignores it.
	Tag string
}

// NotificationHub routes app notifications (*visor.NotifyHub). Publish must not block, as
// it runs on the app's single RPC serve goroutine.
type NotificationHub interface {
	Publish(n NotifyReq)
}
