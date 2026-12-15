-- migrate:up
ALTER TABLE rule_templates RENAME TO paired_templates;
CREATE TABLE rule_templates (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL,
    pattern TEXT NOT NULL CHECK (trim(pattern) <> ''),
    samples TEXT NOT NULL CHECK (json_type(samples) = 'array')
);

INSERT INTO rule_templates(id, name, description, pattern, samples)
SELECT id, name, description, CASE WHEN trim(include_pattern) = '' THEN exclude_pattern ELSE include_pattern END, samples
FROM paired_templates;

-- Use the original id to disambiguate truncated names, retrying existing suffixes.
WITH RECURSIVE extra(id, n, suffix) AS (
    SELECT id, 1, ' #' || id FROM paired_templates
    WHERE trim(include_pattern) <> '' AND trim(exclude_pattern) <> '' AND include_pattern <> exclude_pattern
    UNION ALL
    SELECT e.id, e.n + 1, ' #' || e.id || '-' || (e.n + 1)
    FROM extra e JOIN paired_templates p ON p.id = e.id
    WHERE EXISTS (SELECT 1 FROM paired_templates WHERE name = substr(p.name, 1, 80 - length(e.suffix)) || e.suffix)
)
INSERT INTO rule_templates(name, description, pattern, samples)
SELECT substr(p.name, 1, 80 - length(e.suffix)) || e.suffix, p.description, p.exclude_pattern, p.samples
FROM extra e JOIN paired_templates p ON p.id = e.id
WHERE NOT EXISTS (SELECT 1 FROM paired_templates WHERE name = substr(p.name, 1, 80 - length(e.suffix)) || e.suffix)
ORDER BY p.id;
DROP TABLE paired_templates;

-- migrate:down
ALTER TABLE rule_templates RENAME TO single_templates;
CREATE TABLE rule_templates (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    name TEXT NOT NULL UNIQUE,
    description TEXT NOT NULL,
    include_pattern TEXT NOT NULL,
    exclude_pattern TEXT NOT NULL,
    samples TEXT NOT NULL CHECK (json_type(samples) = 'array'),
    CHECK (include_pattern <> '' OR exclude_pattern <> '')
);
INSERT INTO rule_templates(id, name, description, include_pattern, exclude_pattern, samples)
SELECT id, name, description, pattern, '', samples FROM single_templates;
DROP TABLE single_templates;
