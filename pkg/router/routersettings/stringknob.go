// Package routersettings pkg/router/routersettings/stringknob.go c2-net-routing
//
// KindString knobs hold text checked by their own validator, stored outside the int64
// payload and appVals.
package routersettings

import (
	"fmt"
	"strings"
)

// appText holds per-app overrides of KindString knobs, guarded by mu like appVals.
//
//nolint:gochecknoglobals // the catalog IS package state, by design
var appText = map[string]map[string]string{}

// Text reads a KindString knob, nil-safe. Not named String, or a *Knob would print its
// value in logs.
func (k *Knob) Text() string {
	if k == nil {
		return ""
	}
	if p := k.str.Load(); p != nil {
		return *p
	}
	return k.def.DefaultText
}

// Text reads a KindString knob through a resolved view — the app's override
// when `route settings --app` set one, else the visor-wide value.
func (v *View) Text(k *Knob) string {
	if k == nil {
		return ""
	}
	if v == nil || k.idx >= len(v.texts) || v.texts[k.idx] == "" {
		return k.Text()
	}
	return v.texts[k.idx]
}

// RegisterString adds a KindString knob. validate runs on every set, and an invalid default
// panics.
func RegisterString(name, def, doc string, validate func(string) error) *Knob {
	if validate != nil {
		if err := validate(def); err != nil {
			panic("routersettings: default of " + name + " is invalid: " + err.Error())
		}
	}
	return register(Def{Name: name, Kind: KindString, DefaultText: def, Doc: doc, Validate: validate})
}

// SetText sets a KindString knob visor-wide if it validates. Empty restores the default, a
// refused value changes nothing.
func SetText(name, raw string) error {
	k := Lookup(name)
	if k == nil {
		return fmt.Errorf("unknown setting %q", name)
	}
	if k.def.Kind != KindString {
		return fmt.Errorf("%s: not a string knob", name)
	}
	v, err := validateText(k, raw)
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	k.str.Store(&v)
	k.set.Store(true)
	bump()
	return nil
}

// setAppText installs a KindString knob's value as app's override.
func setAppText(app, name, raw string) error {
	k := Lookup(name)
	if k == nil {
		return fmt.Errorf("unknown setting %q", name)
	}
	v, err := validateText(k, raw)
	if err != nil {
		return err
	}
	mu.Lock()
	defer mu.Unlock()
	if appText[app] == nil {
		appText[app] = map[string]string{}
	}
	appText[app][name] = v
	bump()
	return nil
}

// validateText trims raw, reads an empty value as the compiled default, and
// runs the knob's validator over the result.
func validateText(k *Knob, raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" {
		v = k.def.DefaultText
	}
	if k.def.Validate != nil {
		if err := k.def.Validate(v); err != nil {
			return "", fmt.Errorf("%s: %w", k.def.Name, err)
		}
	}
	return v, nil
}
