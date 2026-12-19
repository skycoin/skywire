// Package proxystatus pkg/proxystatus/render_skywire.go c2-app-web
package proxystatus

import (
	"bytes"
	"fmt"
	"html"

	"github.com/0magnet/bitree"
)

// writeRouteTree writes the bilateral route tree for snap's tunnels: the
// tunnel census, the layer legend when there is more than one tunnel, and the
// tree itself. Shared by a proxy surface's mux section and each consumer on
// the skywire surface.
func writeRouteTree(b *bytes.Buffer, snap Snapshot) {
	// The tunnel census, above the tree: how many route groups this proxy holds
	// and how they are SPLIT by role. Inside the live region, so each ~1s push
	// re-renders it from the fresh snapshot.
	writeTunnelCount(b, snap)
	// When more than one stream is present, name the two multiplexing LAYERS above
	// the tree so the stream-boundary nodes and per-stream leg bands below are
	// self-explanatory.
	if len(snap.Tunnels) > 1 {
		writeLayerLegend(b)
	}
	b.WriteString(RouteTreeHTML(snap))
}

// RouteTreeHTML is the route tree alone, a <div class="tree"> holding the
// <pre class="bitree">, so another page can embed the status page's tree.
// Every value in it is HTML escaped.
func RouteTreeHTML(snap Snapshot) string {
	hLeft, hLabel, hCols := TreeHeader()
	// Per-hop color classes, keyed by PK: the exit red, each intermediate hop
	// LEVEL its own hue (see hopClassMap). Captured in the StyleCell closure so the
	// PK label cells can be wrapped without disturbing bitree's plain-text layout.
	hopClasses := hopClassMap(snap)
	return `<div class="tree"><pre class="bitree">` +
		bitree.Render(RouteTree(snap), bitree.Options{
			StyleCell: func(text string, kind bitree.CellKind) string {
				return htmlStyleCell(text, kind, hopClasses)
			},
			HeaderLeft:  hLeft,
			HeaderLabel: hLabel,
			HeaderCols:  hCols,
		}) +
		`</pre></div>`
}

// TunnelRoleCounts counts snap's tunnels labeled active and standby. An
// unlabeled tunnel is in neither count.
func TunnelRoleCounts(snap Snapshot) (active, standby int) {
	for _, t := range snap.Tunnels {
		switch tunnelRole(t.Role) {
		case RoleActive:
			active++
		case RoleStandby:
			standby++
		}
	}
	return active, standby
}

// ConsumerSnapshot is the view of one consumer that the route tree renders.
func ConsumerSnapshot(snap Snapshot, c Consumer) Snapshot {
	sub := Snapshot{Surface: snap.Surface, SelfPK: snap.SelfPK, Tunnels: c.Tunnels}
	if len(c.Tunnels) > 0 {
		sub.MuxEnabled = c.Tunnels[0].MuxEnabled
		sub.Legs = c.Tunnels[0].Legs
	}
	return sub
}

// writeConsumersSection is the skywire surface's content: a table of every
// app and subsystem holding a route or a direct stream, then each one's route
// tree.
func writeConsumersSection(b *bytes.Buffer, snap Snapshot) {
	if snap.Surface != SurfaceSkywire {
		return
	}
	writeDomainRoutes(b, snap.DomainRoutes)
	fmt.Fprintf(b, `<section><h2>route users <small>%d</small></h2>`, len(snap.Consumers))
	if len(snap.Consumers) == 0 {
		b.WriteString(`<p class="empty">Nothing on this visor holds a route or a direct stream right now.</p></section>`)
		return
	}
	b.WriteString(`<table class="strm"><thead><tr><th>user</th><th>state</th><th class="num">tunnels</th>` +
		`<th class="num">live legs</th><th class="num">↑ sent</th><th class="num">↓ recv</th><th>far end</th></tr></thead><tbody>`)
	for _, c := range snap.Consumers {
		var legs int
		var sent, recv uint64
		ends := map[string]struct{}{}
		var endList []string
		for _, t := range c.Tunnels {
			if _, ok := ends[t.ExitPK]; !ok {
				ends[t.ExitPK] = struct{}{}
				endList = append(endList, t.ExitPK)
			}
			for _, l := range t.Legs {
				if l.Alive {
					legs++
				}
				sent += l.SentBytes
				recv += l.RecvBytes
			}
		}
		for _, pk := range c.DmsgPeers {
			if _, ok := ends[pk]; !ok {
				ends[pk] = struct{}{}
				endList = append(endList, pk)
			}
		}
		state := "stopped"
		switch {
		case c.Inbound:
			state = "accepted"
		case c.Running:
			state = "running"
		case c.Name == "visor":
			state = "running"
		}
		if len(c.DmsgPeers) > 0 {
			state += fmt.Sprintf(", %d over dmsg", len(c.DmsgPeers))
		}
		fmt.Fprintf(b, `<tr><td>%s</td><td>%s</td><td class="num">%d</td><td class="num">%d</td>`+
			`<td class="num">%s</td><td class="num">%s</td><td>`,
			html.EscapeString(c.Name), state, len(c.Tunnels), legs, compactBytes(sent), compactBytes(recv))
		for i, pk := range endList {
			if i > 0 {
				b.WriteString(`<br>`)
			}
			fmt.Fprintf(b, `<code data-copy="%s">%s</code>`, html.EscapeString(pk), html.EscapeString(pk))
		}
		b.WriteString(`</td></tr>`)
	}
	b.WriteString(`</tbody></table></section>`)

	for _, c := range snap.Consumers {
		fmt.Fprintf(b, `<section><h2>%s</h2>`, html.EscapeString(c.Name))
		if len(c.Tunnels) > 0 || len(c.DmsgPeers) == 0 {
			writeRouteTree(b, ConsumerSnapshot(snap, c))
		}
		if len(c.DmsgPeers) > 0 {
			fmt.Fprintf(b, `<p>%d connection(s) over dmsg, which use no route group.</p>`, len(c.DmsgPeers))
		}
		b.WriteString(`</section>`)
	}
	writeTreeLegend(b)
}

// writeDomainRoutes is the table of per-domain upstreams: which exit each
// domain leaves through. Nothing is written when no rule is set.
func writeDomainRoutes(b *bytes.Buffer, routes []DomainRoute) {
	if len(routes) == 0 {
		return
	}
	b.WriteString(`<section><h2>domain routes</h2><table class="strm"><thead><tr>` +
		`<th>domain</th><th>upstream</th><th>via</th></tr></thead><tbody>`)
	for _, r := range routes {
		suffix := r.Suffix
		if suffix == "*" {
			suffix = "everything else"
		}
		fmt.Fprintf(b, `<tr><td>%s</td><td><code>%s</code></td><td>%s</td></tr>`,
			html.EscapeString(suffix), html.EscapeString(r.Upstream), html.EscapeString(r.Via))
	}
	b.WriteString(`</tbody></table></section>`)
}
