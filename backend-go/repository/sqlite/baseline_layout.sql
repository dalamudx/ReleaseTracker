-- Ordered semantic layout of the released application tables, independent of indexes and SQL formatting.
SELECT descriptor FROM (
    SELECT m.name AS tbl, 0 AS kind, c.cid AS id, 0 AS seq,
           json_array('column', m.name, c.name, c.type, c."notnull", c.dflt_value, c.pk, c.hidden) AS descriptor
    FROM sqlite_schema m, pragma_table_xinfo(m.name) c
    WHERE m.type = 'table' AND m.name NOT GLOB 'sqlite_*' AND m.name != 'schema_migrations'
    UNION ALL
    SELECT m.name, 1, f.id, f.seq,
           json_array('fk', m.name, f."from", f."table", f."to", f.on_update, f.on_delete, f.match)
    FROM sqlite_schema m, pragma_foreign_key_list(m.name) f
    WHERE m.type = 'table' AND m.name NOT GLOB 'sqlite_*' AND m.name != 'schema_migrations'
) ORDER BY tbl, kind, id, seq;
