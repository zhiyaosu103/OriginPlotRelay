PRAGMA foreign_keys = ON;
PRAGMA user_version = 1;

BEGIN;

CREATE TABLE catalog_resource (
    id INTEGER PRIMARY KEY,
    uri TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL CHECK (kind IN ('contract', 'style', 'doc')),
    domain TEXT NOT NULL CHECK (length(domain) > 0),
    title TEXT NOT NULL CHECK (length(title) > 0),
    summary TEXT NOT NULL CHECK (length(summary) > 0),
    min_version INTEGER NOT NULL CHECK (min_version >= 0),
    plot_family TEXT,
    search_terms TEXT NOT NULL DEFAULT '',
    mime_type TEXT NOT NULL CHECK (mime_type IN ('application/json', 'text/markdown')),
    body TEXT NOT NULL CHECK (length(body) > 0),
    source TEXT NOT NULL CHECK (length(source) > 0),
    CHECK (
        (kind = 'contract' AND uri GLOB 'origin://contracts/*/*') OR
        (kind = 'style' AND uri GLOB 'origin://styles/2027/*') OR
        (kind = 'doc' AND uri GLOB 'origin://docs/2027/*/*')
    ),
    CHECK (kind != 'contract' OR mime_type = 'application/json'),
    CHECK (mime_type != 'application/json' OR json_valid(body))
) STRICT;

CREATE INDEX catalog_resource_facets
    ON catalog_resource (domain, kind, min_version, plot_family, uri);

CREATE TABLE catalog_scene (
    resource_id INTEGER NOT NULL REFERENCES catalog_resource (id) ON DELETE CASCADE,
    scene TEXT NOT NULL CHECK (scene IN ('core', 'data', 'plot', 'analysis')),
    PRIMARY KEY (resource_id, scene)
) STRICT, WITHOUT ROWID;

CREATE INDEX catalog_scene_lookup ON catalog_scene (scene, resource_id);

CREATE TABLE catalog_synonym (
    language TEXT NOT NULL CHECK (language IN ('en', 'zh')),
    alias TEXT NOT NULL CHECK (length(alias) > 0),
    canonical_term TEXT NOT NULL CHECK (length(canonical_term) > 0),
    PRIMARY KEY (language, alias, canonical_term)
) STRICT, WITHOUT ROWID;

CREATE VIRTUAL TABLE catalog_fts USING fts5(
    uri, title, search_terms, summary,
    content = 'catalog_resource',
    content_rowid = 'id',
    tokenize = 'unicode61 remove_diacritics 2'
);

COMMIT;
