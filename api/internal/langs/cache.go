package langs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/blobs"
)

// The cache of words (owner, 23/11, "A"): every item generated is kept in R2 for every account (lang/items/<lang>/<id>.json), with
// its test cards written with generic sentences (never someone's text). The same item is never generated again; a report makes it
// again and the new version replaces the old for everyone. lang/items/<lang>/index.json lists what is ready, for the AI.

// Report is a person saying a card is bad.
type Report struct {
	Card   string `json:"card"`
	Reason string `json:"reason"`
	Note   string `json:"note,omitempty"`
	At     string `json:"at"`
}

// CachedItem is one item as kept in R2.
type CachedItem struct {
	ID      string   `json:"id"`
	Item    Item     `json:"item"`
	Model   string   `json:"model"`
	Version int      `json:"version"`
	At      string   `json:"at"`
	Reports []Report `json:"reports,omitempty"`
}

// ReadyItem is one line of the index.
type ReadyItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
	Word  string `json:"word,omitempty"`
}

// ItemCache keeps the items in R2. One server writes the index, one write at a time.
type ItemCache struct {
	Blobs blobs.Store
	mu    sync.Mutex
}

var errNoCache = errors.New("no cache")

const cacheConcurrency = 6

func itemKey(code, id string) string { return "lang/items/" + code + "/" + id + ".json" }
func indexKey(code string) string    { return "lang/items/" + code + "/index.json" }

func (c *ItemCache) read(ctx context.Context, key string, into any) error {
	if c == nil || c.Blobs == nil {
		return errNoCache
	}
	reader, _, err := c.Blobs.Get(ctx, key, nil)
	if err != nil {
		return err
	}
	defer reader.Close()
	raw, err := io.ReadAll(reader)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// Get is a ready item.
func (c *ItemCache) Get(ctx context.Context, code, id string) (CachedItem, error) {
	var item CachedItem
	err := c.read(ctx, itemKey(code, id), &item)
	return item, err
}

// GetMany reads multiple ready items concurrently (bounded concurrency = 6).
// Items missing from the cache are simply omitted from the returned map.
func (c *ItemCache) GetMany(ctx context.Context, code string, ids []string) (map[string]CachedItem, error) {
	if c == nil || c.Blobs == nil {
		return nil, errNoCache
	}
	unique := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" && !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	out := make(map[string]CachedItem, len(unique))
	if len(unique) == 0 {
		return out, nil
	}
	workers := min(cacheConcurrency, len(unique))
	jobs := make(chan string, len(unique))
	for _, id := range unique {
		jobs <- id
	}
	close(jobs)

	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for id := range jobs {
				if stored, err := c.Get(ctx, code, id); err == nil {
					mu.Lock()
					out[id] = stored
					mu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	return out, nil
}

// Index is every ready item of the language.
func (c *ItemCache) Index(ctx context.Context, code string) []ReadyItem {
	var index []ReadyItem
	if c.read(ctx, indexKey(code), &index) != nil {
		return nil
	}
	return index
}

// Put keeps an item (a new version replaces the old) and puts it in the index.
func (c *ItemCache) Put(ctx context.Context, code string, item CachedItem) error {
	if c == nil || c.Blobs == nil {
		return errNoCache
	}
	raw, err := json.Marshal(item)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.Blobs.Put(ctx, itemKey(code, item.ID), raw, "application/json", nil); err != nil {
		return err
	}
	index := c.Index(ctx, code)
	line := ReadyItem{ID: item.ID, Label: item.Item.Label, Kind: item.Item.Kind, Word: item.Item.Word}
	found := false
	for n := range index {
		if index[n].ID == item.ID {
			index[n], found = line, true
		}
	}
	if !found {
		index = append(index, line)
	}
	sort.Slice(index, func(a, b int) bool { return index[a].ID < index[b].ID })
	rawIndex, _ := json.Marshal(index)
	return c.Blobs.Put(ctx, indexKey(code), rawIndex, "application/json", nil)
}

// PutMany stores new items concurrently (bounded concurrency = 6), skipping items already present in the index
// without per-item Get calls, and commits index.json once under c.mu.Lock().
func (c *ItemCache) PutMany(ctx context.Context, code string, items []CachedItem) error {
	if c == nil || c.Blobs == nil {
		return errNoCache
	}
	if len(items) == 0 {
		return nil
	}
	existing := c.Index(ctx, code)
	present := make(map[string]bool, len(existing))
	for _, entry := range existing {
		present[entry.ID] = true
	}
	type pending struct {
		item CachedItem
		raw  []byte
	}
	toWrite := make([]pending, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if item.ID == "" || present[item.ID] || seen[item.ID] {
			continue
		}
		raw, err := json.Marshal(item)
		if err != nil {
			return err
		}
		seen[item.ID] = true
		toWrite = append(toWrite, pending{item: item, raw: raw})
	}
	if len(toWrite) == 0 {
		return nil
	}

	workers := min(cacheConcurrency, len(toWrite))
	jobs := make(chan pending, len(toWrite))
	for _, p := range toWrite {
		jobs <- p
	}
	close(jobs)

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		uploaded = make([]CachedItem, 0, len(toWrite))
		firstErr error
	)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for p := range jobs {
				if err := c.Blobs.Put(ctx, itemKey(code, p.item.ID), p.raw, "application/json", nil); err != nil {
					mu.Lock()
					if firstErr == nil {
						firstErr = err
					}
					mu.Unlock()
					continue
				}
				mu.Lock()
				uploaded = append(uploaded, p.item)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	if len(uploaded) == 0 {
		return firstErr
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	index := c.Index(ctx, code)
	byID := make(map[string]int, len(index))
	for n := range index {
		byID[index[n].ID] = n
	}
	for _, item := range uploaded {
		line := ReadyItem{ID: item.ID, Label: item.Item.Label, Kind: item.Item.Kind, Word: item.Item.Word}
		if pos, ok := byID[item.ID]; ok {
			index[pos] = line
		} else {
			byID[item.ID] = len(index)
			index = append(index, line)
		}
	}
	sort.Slice(index, func(a, b int) bool { return index[a].ID < index[b].ID })
	rawIndex, _ := json.Marshal(index)
	if err := c.Blobs.Put(ctx, indexKey(code), rawIndex, "application/json", nil); err != nil {
		return err
	}
	return firstErr
}

// inPiece are the ready items whose words are all in the piece (only those go to the AI).
func inPiece(ready []ReadyItem, piece []string) []ReadyItem {
	words := map[string]bool{}
	for _, word := range tokens(strings.Join(piece, " ")) {
		words[word] = true
	}
	all := func(text string) bool {
		list := tokens(strings.ReplaceAll(text, "_", " "))
		if len(list) == 0 {
			return false
		}
		for _, word := range list {
			if !words[word] {
				return false
			}
		}
		return true
	}
	out := []ReadyItem{}
	for _, item := range ready {
		if all(item.Label) || all(item.ID) || (item.Word != "" && all(item.Word)) {
			out = append(out, item)
		}
	}
	return out
}

func stampNow(now time.Time) string { return Stamp(now) }
