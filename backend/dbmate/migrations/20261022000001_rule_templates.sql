-- migrate:up
CREATE TABLE rule_templates (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL,
    include_pattern TEXT NOT NULL,
    exclude_pattern TEXT NOT NULL,
    samples TEXT NOT NULL CHECK (json_type(samples) = 'array'),
    CHECK (include_pattern <> '' OR exclude_pattern <> '')
);

-- migrate:down
DROP TABLE rule_templates;
