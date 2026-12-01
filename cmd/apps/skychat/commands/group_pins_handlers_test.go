package commands

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

// groupPinsAPI records the pin and permissions calls.
type groupPinsAPI struct {
	groupAPI
	pins  []visorapi.GroupPinArgs
	perms []visorapi.GroupPermissionsArgs
}

func (a *groupPinsAPI) GroupPin(args visorapi.GroupPinArgs) (visorapi.GroupInfo, error) {
	a.pins = append(a.pins, args)
	return visorapi.GroupInfo{ID: args.ID}, nil
}

func (a *groupPinsAPI) GroupSetPermissions(args visorapi.GroupPermissionsArgs) (visorapi.GroupInfo, error) {
	a.perms = append(a.perms, args)
	return visorapi.GroupInfo{ID: args.ID, SlowModeSec: 30}, nil
}

func TestGroupItemHandler_PinAndPermissions(t *testing.T) {
	fake := &groupPinsAPI{}
	withFakePairRPC(t, fake)
	h := groupItemHandler()
	pk, _ := cipher.GenerateKeyPair()

	rr := httptest.NewRecorder()
	body := `{"sender":"` + pk.Hex() + `","ts":` + strconv.Itoa(42) + `,"pin":true}`
	h(rr, httptest.NewRequest(http.MethodPost, "/group/gid-9/pin", strings.NewReader(body)))
	if rr.Code != http.StatusOK || len(fake.pins) != 1 || fake.pins[0] != (visorapi.GroupPinArgs{ID: "gid-9", SenderPK: pk, TS: 42, Pin: true}) {
		t.Fatalf("pin: code=%d pins=%+v", rr.Code, fake.pins)
	}

	rr = httptest.NewRecorder()
	h(rr, httptest.NewRequest(http.MethodPost, "/group/gid-9/pin", strings.NewReader(`{"sender":"nope","ts":1}`)))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("bad sender: code=%d", rr.Code)
	}

	rr = httptest.NewRecorder()
	h(rr, httptest.NewRequest(http.MethodPost, "/group/gid-9/permissions", strings.NewReader(`{"set":{"photos":false},"slow_mode":"30s"}`)))
	if rr.Code != http.StatusOK || len(fake.perms) != 1 || fake.perms[0].ID != "gid-9" || fake.perms[0].SlowMode != "30s" || fake.perms[0].Set["photos"] {
		t.Fatalf("permissions: code=%d perms=%+v", rr.Code, fake.perms)
	}
	if !strings.Contains(rr.Body.String(), `"slow_mode_sec":30`) {
		t.Fatalf("permissions answer = %s", rr.Body.String())
	}
}
