// Package visor pkg/visor/contacts.go c3-vis-core
package visor

import (
	"bytes"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"github.com/skycoin/skywire/pkg/cipher"
	"github.com/skycoin/skywire/pkg/contacts"
	"github.com/skycoin/skywire/pkg/skyenv"
	"github.com/skycoin/skywire/pkg/skymail"
	"github.com/skycoin/skywire/pkg/skymailbridge"
	"github.com/skycoin/skywire/pkg/visor/visorconfig"
)

// contactBook opens the address book on first use.
type contactBook struct {
	once  sync.Once
	store *contacts.Store
	err   error
}

// contactsDir is "contacts" beside the local path, as the mailbox is, so the
// wasm visor keeps the book across a reload.
func contactsDir(conf *visorconfig.V1) string {
	return filepath.Join(filepath.Dir(filepath.Clean(conf.LocalPath)), "contacts")
}

func (v *Visor) contactStore() (*contacts.Store, error) {
	b := &v.contacts
	b.once.Do(func() { b.store, b.err = contacts.OpenStore(contactsDir(v.conf)) })
	return b.store, b.err
}

// ContactsList implements visorapi.API.
func (v *Visor) ContactsList() ([]contacts.Contact, error) {
	s, err := v.contactStore()
	if err != nil {
		return nil, err
	}
	return s.List()
}

// ContactsPut implements visorapi.API.
func (v *Visor) ContactsPut(c contacts.Contact) (*contacts.Contact, error) {
	s, err := v.contactStore()
	if err != nil {
		return nil, err
	}
	c, err = s.Put(c)
	if err != nil {
		return nil, err
	}
	return &c, nil
}

// ContactsDelete implements visorapi.API.
func (v *Visor) ContactsDelete(uid string) error {
	s, err := v.contactStore()
	if err != nil {
		return err
	}
	return s.Delete(uid)
}

// ContactsImport implements visorapi.API.
func (v *Visor) ContactsImport(vcf []byte) (int, error) {
	s, err := v.contactStore()
	if err != nil {
		return 0, err
	}
	return s.Import(bytes.NewReader(vcf))
}

// ContactsExport implements visorapi.API.
func (v *Visor) ContactsExport() ([]byte, error) {
	s, err := v.contactStore()
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	err = s.Export(&buf)
	return buf.Bytes(), err
}

// appContactNames is the book as key hex to name for the app named appName,
// or nil when that app may not read it or the book cannot be read.
func (v *Visor) appContactNames(appName string) map[string]string {
	if appName != skyenv.SkychatName {
		return nil
	}
	list, err := v.ContactsList()
	if err != nil {
		return nil
	}
	return contacts.Names(list)
}

// contactNamesTTL is how long the contacts as resolver names are reused, so a
// page that loads many files reads the book once.
const contactNamesTTL = 3 * time.Second

// contactNameCache holds the book as resolver names and the problems already
// logged, so each is logged once.
type contactNameCache struct {
	mu     sync.Mutex
	names  map[string]contacts.NamedVisor
	at     time.Time
	logged map[string]bool
}

// contactResolverNames is the book as resolver names (pkg/contacts
// ResolverNames), minus any the visor's own aliases already answer.
func (v *Visor) contactResolverNames() map[string]contacts.NamedVisor {
	c := &v.contactNames
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.names != nil && time.Since(c.at) < contactNamesTTL {
		return c.names
	}
	list, err := v.ContactsList()
	if err != nil {
		return c.names
	}
	names, problems := contacts.ResolverNames(list)
	builtin := v.browseAliases()
	if v.conf != nil && v.conf.DmsgWeb != nil {
		builtin[v.conf.DmsgWeb.Alias] = v.conf.PK
	}
	if v.conf != nil && v.conf.SkynetWeb != nil {
		builtin[v.conf.SkynetWeb.Alias] = v.conf.PK
	}
	for label, nv := range names {
		if _, ok := builtin[label]; ok {
			problems = append(problems, fmt.Sprintf("contact %q: %q is a built-in name", nv.Name, label))
			delete(names, label)
		}
	}
	if c.logged == nil {
		c.logged = make(map[string]bool)
	}
	for _, p := range problems {
		if !c.logged[p] {
			c.logged[p] = true
			v.log.Warnf("contact name not resolvable: %s", p)
		}
	}
	c.names, c.at = names, time.Now()
	return names
}

// contactNameLookup resolves a contact label for the resolving proxies,
// SkyDNS and the browse proxy (skynetweb.NameLookup).
func (v *Visor) contactNameLookup(label string) (cipher.PubKey, map[string]uint16, bool) {
	nv, ok := v.contactResolverNames()[label]
	return nv.PK, nv.Services, ok
}

// appContactResolverNames is the contacts as resolver names for the app named
// appName, or nil when that app may not read them. Only SkyDNS needs them.
func (v *Visor) appContactResolverNames(appName string) map[string]contacts.NamedVisor {
	if appName != skyenv.SkyDNSName {
		return nil
	}
	return v.contactResolverNames()
}

// ChatContactSave lets skychat's address book add a key to the visor's, so a
// contact saved in either shows in both.
func (h chatHost) ChatContactSave(pk cipher.PubKey, name string) (bool, error) {
	s, err := h.v.contactStore()
	if err != nil {
		return false, err
	}
	return s.KeySave(pk, name)
}

// ChatContactForget takes a key skychat's address book removed off the
// visor's, with the mail addresses at that key.
func (h chatHost) ChatContactForget(pk cipher.PubKey) error {
	s, err := h.v.contactStore()
	if err != nil {
		return err
	}
	return s.KeyForget(pk, func(addr string) bool {
		for _, sfx := range skymail.Suffixes {
			if got, _, ok, err := skymailbridge.ParseRecipient(addr, sfx, "a"); err == nil && ok && got == pk {
				return true
			}
		}
		return false
	})
}
