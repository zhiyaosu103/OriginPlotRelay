package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	_ "modernc.org/sqlite"
	"modernc.org/sqlite/vfs"
)

const schemaVersion = 1

var (
	resourcePath = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*(/[a-z0-9][a-z0-9_-]*)*$`)
	ErrNotFound  = errors.New("catalog resource not found")
)

type Entry struct {
	URI     string   `json:"uri"`
	Title   string   `json:"title"`
	Scenes  []string `json:"scenes,omitempty"`
	Summary string   `json:"summary,omitempty"`
}

type Resource struct {
	Entry
	Kind        string          `json:"kind"`
	Domain      string          `json:"domain"`
	MinVersion  int             `json:"min_version"`
	PlotFamily  string          `json:"plot_family,omitempty"`
	SearchTerms []string        `json:"search_terms,omitempty"`
	MIMEType    string          `json:"mime_type"`
	Body        json.RawMessage `json:"body"`
	Source      string          `json:"source"`
}

type Filters struct {
	Domain        string
	Scene         string
	Kind          string
	ClientVersion int
	MinVersion    int
	PlotFamily    string
	Limit         int
	Offset        int
}

type lookupKey struct {
	Query   string
	Filters Filters
}
type Catalog struct {
	cacheMu    sync.Mutex
	cache      map[lookupKey][]Entry
	db         *sql.DB
	dictionary []replacement
	fs         *vfs.FS
}

func sourceURL(path, mode string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	name := filepath.ToSlash(absolute)
	if !strings.HasPrefix(name, "/") {
		name = "/" + name
	}
	u := url.URL{Scheme: "file", Path: name, RawQuery: "mode=" + mode}
	return u.String(), nil
}

func Open(ctx context.Context, path string) (*Catalog, error) {
	dsn, err := sourceURL(path, "ro")
	if err != nil {
		return nil, err
	}
	return open(ctx, dsn)
}

func OpenFS(ctx context.Context, files fs.FS, path string) (*Catalog, error) {
	if !fs.ValidPath(path) || path == "." {
		return nil, errors.New("invalid catalog file path")
	}
	name, mount, err := vfs.New(files)
	if err != nil {
		return nil, err
	}
	parts := strings.Split(path, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	u := url.URL{Scheme: "file", Opaque: strings.Join(parts, "/"), RawQuery: "mode=ro&vfs=" + url.QueryEscape(name)}
	c, err := open(ctx, u.String())
	if err != nil {
		return nil, errors.Join(err, mount.Close())
	}
	c.fs = mount
	return c, nil
}

func open(ctx context.Context, dsn string) (*Catalog, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	catalog, err := load(ctx, db)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return catalog, nil
}

func load(ctx context.Context, db *sql.DB) (*Catalog, error) {
	var version int
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return nil, err
	}
	if version != schemaVersion {
		return nil, fmt.Errorf("unsupported catalog schema version %d", version)
	}
	rows, err := db.QueryContext(ctx, "SELECT language, alias, canonical_term FROM catalog_synonym ORDER BY 1, 2, 3")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var synonyms []Synonym
	for rows.Next() {
		var item Synonym
		if err := rows.Scan(&item.Language, &item.Alias, &item.Canonical); err != nil {
			return nil, err
		}
		synonyms = append(synonyms, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &Catalog{db: db, dictionary: replacements(synonyms)}, nil
}

func (c *Catalog) Close() error {
	err := c.db.Close()
	if c.fs != nil {
		return errors.Join(err, c.fs.Close())
	}
	return err
}

const scenesSQL = `(SELECT group_concat(scene, ',') FROM
    (SELECT scene FROM catalog_scene WHERE resource_id = r.id ORDER BY scene))`

func (c *Catalog) Read(ctx context.Context, uri string) (Resource, error) {
	var resource Resource
	var raw []byte
	var scenes string
	err := c.db.QueryRowContext(ctx, `SELECT r.uri, r.title, r.summary, `+scenesSQL+`,
        r.kind, r.domain, r.min_version, coalesce(r.plot_family, ''), r.mime_type, r.body, r.source
        FROM catalog_resource r WHERE r.uri = ?`, uri).Scan(
		&resource.URI, &resource.Title, &resource.Summary, &scenes, &resource.Kind, &resource.Domain,
		&resource.MinVersion, &resource.PlotFamily, &resource.MIMEType, &raw, &resource.Source,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Resource{}, ErrNotFound
	}
	if err != nil {
		return Resource{}, err
	}
	resource.Scenes = strings.Split(scenes, ",")
	if resource.MIMEType == "application/json" {
		resource.Body = raw
	} else {
		resource.Body, err = json.Marshal(string(raw))
	}
	return resource, err
}

func (c *Catalog) Lookup(ctx context.Context, query string, f Filters) ([]Entry, error) {
	query = strings.TrimSpace(query)
	if query == "" || !utf8.ValidString(query) || utf8.RuneCountInString(query) > 512 {
		return nil, errors.New("query must contain 1–512 characters")
	}
	if f.Limit < 0 || f.Limit > 50 || f.ClientVersion < 0 || f.MinVersion < 0 || f.Offset < 0 {
		return nil, errors.New("invalid catalog limits or version")
	}
	if f.Limit == 0 {
		f.Limit = 10
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := lookupKey{query, f}
	cacheable := len(f.Domain)+len(f.Scene)+len(f.Kind)+len(f.PlotFamily) <= 256
	if cacheable {
		c.cacheMu.Lock()
		cached, found := c.cache[key]
		c.cacheMu.Unlock()
		if found {
			return cloneEntries(cached), nil
		}
	}
	querySQL := `SELECT r.uri, r.title, r.summary, ` + scenesSQL
	orderSQL := " ORDER BY r.uri"
	var args []any
	if strings.HasPrefix(strings.ToLower(query), "origin://") {
		querySQL += " FROM catalog_resource r WHERE r.uri = ?"
		args = append(args, query)
	} else {
		match := matchExpression(query, c.dictionary)
		if match == "" {
			return []Entry{}, nil
		}
		querySQL += " FROM catalog_fts JOIN catalog_resource r ON r.id = catalog_fts.rowid WHERE catalog_fts MATCH ?"
		orderSQL = " ORDER BY bm25(catalog_fts, 8.0, 5.0, 3.0, 1.0), r.uri"
		args = append(args, match)
	}
	for _, filter := range []struct{ clause, value string }{
		{"r.domain = ?", f.Domain}, {"r.kind = ?", f.Kind}, {"r.plot_family = ?", f.PlotFamily},
		{"EXISTS (SELECT 1 FROM catalog_scene s WHERE s.resource_id = r.id AND s.scene = ?)", f.Scene},
	} {
		if filter.value != "" {
			querySQL += " AND " + filter.clause
			args = append(args, filter.value)
		}
	}
	if f.ClientVersion != 0 {
		querySQL += " AND r.min_version <= ?"
		args = append(args, f.ClientVersion)
	}
	if f.MinVersion != 0 {
		querySQL += " AND r.min_version >= ?"
		args = append(args, f.MinVersion)
	}
	rows, err := c.db.QueryContext(ctx, querySQL+orderSQL+" LIMIT ? OFFSET ?", append(args, f.Limit, f.Offset)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := make([]Entry, 0)
	for rows.Next() {
		var entry Entry
		var scenes string
		if err := rows.Scan(&entry.URI, &entry.Title, &entry.Summary, &scenes); err != nil {
			return nil, err
		}
		entry.Scenes = strings.Split(scenes, ",")
		results = append(results, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if cacheable {
		c.cacheMu.Lock()
		if c.cache == nil || len(c.cache) >= 128 {
			c.cache = make(map[lookupKey][]Entry)
		}
		c.cache[key] = cloneEntries(results)
		c.cacheMu.Unlock()
	}
	return results, nil
}

func cloneEntries(in []Entry) []Entry {
	out := make([]Entry, len(in))
	copy(out, in)
	for i := range out {
		out[i].Scenes = append([]string(nil), out[i].Scenes...)
	}
	return out
}
