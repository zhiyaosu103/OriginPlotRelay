package catalog

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
	schema "origin-mcp/catalog"
)

func Build(ctx context.Context, path string, resources []Resource, synonyms []Synonym) error {
	if len(resources) == 0 {
		return errors.New("catalog requires at least one resource")
	}
	resources = append([]Resource(nil), resources...)
	sort.Slice(resources, func(i, j int) bool { return resources[i].URI < resources[j].URI })

	scratch, err := os.CreateTemp(filepath.Dir(path), ".catalog-*.sqlite")
	if err != nil {
		return err
	}
	name := scratch.Name()
	defer os.Remove(name)
	if err := scratch.Close(); err != nil {
		return err
	}
	dsn, err := sourceURL(name, "rw")
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	populateErr := populate(ctx, db, resources, synonyms)
	if err := errors.Join(populateErr, db.Close()); err != nil {
		return err
	}
	// Publish the complete SQLite file without overwriting a prior build.
	return os.Link(name, path)
}

func populate(ctx context.Context, db *sql.DB, resources []Resource, synonyms []Synonym) error {
	if _, err := db.ExecContext(ctx, schema.SQL); err != nil {
		return fmt.Errorf("initialize SQLite catalog with FTS5: %w", err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	dictionary := replacements(synonyms)
	for _, item := range synonyms {
		if lex(item.Alias) == "" || lex(item.Canonical) == "" {
			return errors.New("catalog synonyms require a valid alias and canonical term")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO catalog_synonym VALUES (?, ?, ?)",
			item.Language, item.Alias, item.Canonical); err != nil {
			return fmt.Errorf("insert synonym %q: %w", item.Alias, err)
		}
	}
	for index, resource := range resources {
		if err := insert(ctx, tx, index+1, resource, dictionary); err != nil {
			return fmt.Errorf("insert %s: %w", resource.URI, err)
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO catalog_fts(catalog_fts) VALUES ('rebuild')"); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO catalog_fts(catalog_fts, rank) VALUES ('integrity-check', 1)"); err != nil {
		return fmt.Errorf("verify FTS5 contents: %w", err)
	}
	return tx.Commit()
}

func insert(ctx context.Context, tx *sql.Tx, id int, r Resource, dictionary []replacement) error {
	if !validURI(r.Kind, r.URI) || !resourcePath.MatchString(r.Domain) || strings.Contains(r.Domain, "/") ||
		len(r.Scenes) == 0 {
		return errors.New("resource needs a canonical URI, domain and at least one scene")
	}
	body, err := resourceBody(r)
	if err != nil {
		return err
	}
	text := strings.Join(append(append([]string(nil), r.SearchTerms...), r.Title, r.Summary), " ")
	if _, err := tx.ExecContext(ctx, `INSERT INTO catalog_resource
        (id, uri, kind, domain, title, summary, min_version, plot_family, search_terms, mime_type, body, source)
        VALUES (?, ?, ?, ?, ?, ?, ?, nullif(?, ''), ?, ?, ?, ?)`,
		id, r.URI, r.Kind, r.Domain, r.Title, r.Summary, r.MinVersion, r.PlotFamily,
		normalize(text, dictionary), r.MIMEType, body, r.Source); err != nil {
		return err
	}
	scenes := append([]string(nil), r.Scenes...)
	sort.Strings(scenes)
	for _, scene := range scenes {
		if _, err := tx.ExecContext(ctx, "INSERT INTO catalog_scene VALUES (?, ?)", id, scene); err != nil {
			return err
		}
	}
	return nil
}

func validURI(kind, uri string) bool {
	prefix, minParts := "", 0
	switch kind {
	case "contract":
		prefix, minParts = "origin://contracts/", 2
	case "style":
		prefix, minParts = "origin://styles/2027/", 1
	case "doc":
		prefix, minParts = "origin://docs/2027/", 2
	default:
		return false
	}
	path, ok := strings.CutPrefix(uri, prefix)
	if !ok || !resourcePath.MatchString(path) {
		return false
	}
	parts := strings.Count(path, "/") + 1
	return parts == minParts || kind == "doc" && parts > minParts
}

func resourceBody(r Resource) (string, error) {
	switch r.MIMEType {
	case "text/markdown":
		var body string
		if err := json.Unmarshal(r.Body, &body); err != nil {
			return "", err
		}
		return strings.ReplaceAll(body, "\r\n", "\n"), nil
	case "application/json":
		if !json.Valid(r.Body) {
			return "", errors.New("invalid JSON resource body")
		}
		if r.Kind == "contract" {
			var fields struct {
				Schema  *jsonschema.Schema `json:"input_schema"`
				Example map[string]any     `json:"example"`
			}
			if err := json.Unmarshal(r.Body, &fields); err != nil {
				return "", err
			}
			if fields.Schema == nil || fields.Example == nil {
				return "", errors.New("contract requires an input schema and an input example")
			}
			resolved, err := fields.Schema.Resolve(nil)
			if err != nil {
				return "", fmt.Errorf("invalid input schema: %w", err)
			}
			if err := resolved.Validate(fields.Example); err != nil {
				return "", fmt.Errorf("invalid input example: %w", err)
			}
		}
		var body bytes.Buffer
		if err := json.Compact(&body, r.Body); err != nil {
			return "", err
		}
		return body.String(), nil
	default:
		return "", errors.New("unsupported catalog resource MIME type")
	}
}
