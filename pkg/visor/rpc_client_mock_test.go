// Calls every API method on the mock by reflection. It walks the interface, since calling
// the promoted mutex methods would deadlock.
package visor

import (
	"math/rand"
	"reflect"
	"testing"
	"time"

	"github.com/skycoin/skywire/pkg/visor/visorapi"
)

func TestMockRPCClient_AllMethods(t *testing.T) {
	_, api, err := visorapi.NewMockRPCClient(rand.New(rand.NewSource(1)), 5, 5) //nolint:gosec
	if err != nil {
		t.Fatal(err)
	}
	if api == nil {
		t.Fatal("nil mock")
	}

	apiType := reflect.TypeFor[visorapi.API]()
	v := reflect.ValueOf(api)

	for method := range apiType.Methods() {
		name := method.Name
		fn := v.MethodByName(name)
		ft := fn.Type()

		args := make([]reflect.Value, ft.NumIn())
		for j := 0; j < ft.NumIn(); j++ {
			args[j] = reflect.Zero(ft.In(j))
		}

		done := make(chan struct{})
		go func() {
			defer func() { _ = recover() }() //nolint
			defer close(done)
			if ft.IsVariadic() {
				fn.CallSlice(args)
			} else {
				fn.Call(args)
			}
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("method %s did not return within 5s on zero-value input", name)
		}
	}
}
