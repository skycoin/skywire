// Package visor pkg/visor/hypervisor_handlers_ui2_wallet.go c3-vis-core
package visor

// The wallet tab frames skycoin-web's own wallet, which the hypervisor
// forwards at wallet/web/ while that app runs, or else the built-in wallet at
// wallet/pages/, and the coin node settings page.

import (
	"net/http"

	"github.com/skycoin/skywire/pkg/app/launcher"
	"github.com/skycoin/skywire/pkg/httputil"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/visor/ui2"
)

func (hv *Hypervisor) ui2WalletRoutes(r *httputil.Router) {
	r.Get("/visors/{pk}/wallet", hv.withCtx(hv.ui2VisorCtx, func(w http.ResponseWriter, r *http.Request, _ *httpCtx) {
		appRunning := launcher.GetHTTPHandler(skyenv.SkycoinWebName) != nil
		hv.render(w, r, ui2.WalletPage(r.PathValue("pk"), appRunning))
	}))
}
