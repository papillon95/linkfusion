package fakeip

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"time"
)

// MaxSavedAge is how old a saved pool may be and still be loaded. Programs
// keep DNS answers for minutes at most, so after a day the mapping is of no
// use and a fresh random start is better.
var MaxSavedAge = 24 * time.Hour

// savedPool is the file format of Save.
type savedPool struct {
	Version int          `json:"version"`
	SavedAt time.Time    `json:"saved_at"`
	First   string       `json:"first"`
	Size    uint32       `json:"size"`
	Next    uint32       `json:"next"`
	Entries []savedEntry `json:"entries"`
}

type savedEntry struct {
	Name string `json:"name"`
	IP   string `json:"ip"`
}

// Dirty reports whether the pool handed out an address since it was
// created, loaded or last saved.
func (p *Pool) Dirty() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dirty
}

// Save writes the mapping to path atomically (a temporary file renamed
// over it), so a pool loaded after a restart maps the addresses programs
// still remember back to the same names.
func (p *Pool) Save(path string) error {
	p.mu.Lock()
	sp := savedPool{Version: 1, SavedAt: time.Now().UTC(), First: u32(p.first).String(), Size: p.size, Next: p.next,
		Entries: make([]savedEntry, 0, len(p.byIP))}
	for ip, name := range p.byIP {
		sp.Entries = append(sp.Entries, savedEntry{Name: name, IP: u32(ip).String()})
	}
	p.dirty = false
	p.mu.Unlock()

	err := writeAtomic(path, sp)
	if err != nil {
		p.mu.Lock()
		p.dirty = true // try again next time
		p.mu.Unlock()
	}
	return err
}

func writeAtomic(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
	}
	return err
}

// LoadPool returns a pool like NewPool(size) holding the mapping Save wrote
// to path. When the file is missing, older than MaxSavedAge, damaged or
// made for another pool size, it returns a fresh NewPool(size) together
// with an error saying why; the pool is always usable.
func LoadPool(path string, size int) (*Pool, error) {
	p := NewPool(size)
	if err := p.load(path); err != nil {
		return p, err
	}
	return p, nil
}

func (p *Pool) load(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var sp savedPool
	if err := json.Unmarshal(b, &sp); err != nil {
		return fmt.Errorf("%s is damaged: %w", path, err)
	}
	if sp.Version != 1 {
		return fmt.Errorf("%s: unknown version %d", path, sp.Version)
	}
	if age := time.Since(sp.SavedAt); age > MaxSavedAge || age < -MaxSavedAge {
		return fmt.Errorf("%s is stale (saved %s)", path, sp.SavedAt.Format(time.RFC3339))
	}
	if sp.First != u32(p.first).String() || sp.Size != p.size || sp.Next >= p.size {
		return errors.New(path + " was saved for another address range")
	}
	byIP := make(map[uint32]string, len(sp.Entries))
	byName := make(map[string]uint32, len(sp.Entries))
	for _, e := range sp.Entries {
		a, err := netip.ParseAddr(e.IP)
		name := norm(e.Name)
		if err != nil || !a.Is4() || name == "" {
			return fmt.Errorf("%s is damaged: bad entry %q=%q", path, e.Name, e.IP)
		}
		ip := u32v(a)
		if ip < p.first || ip-p.first >= p.size {
			return fmt.Errorf("%s is damaged: %s is outside the pool", path, e.IP)
		}
		if _, dup := byIP[ip]; dup {
			return fmt.Errorf("%s is damaged: %s appears twice", path, e.IP)
		}
		if _, dup := byName[name]; dup {
			return fmt.Errorf("%s is damaged: %s appears twice", path, name)
		}
		byIP[ip], byName[name] = name, ip
	}
	p.mu.Lock()
	// The file can be up to one save interval old (after a crash): the
	// addresses handed out since then are unknown here, and they sit right
	// where allocation resumes. Skip past them, so a program still holding
	// one is refused rather than sent to a different site.
	gap := min(uint32(4096), sp.Size/16)
	p.byIP, p.byName, p.next, p.dirty = byIP, byName, (sp.Next+gap)%sp.Size, false
	p.mu.Unlock()
	return nil
}

func u32v(a netip.Addr) uint32 {
	b := a.As4()
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}
