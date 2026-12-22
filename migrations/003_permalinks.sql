-- +goose Up
-- AUTOINCREMENT preserves the high-water mark even if the latest entry is deleted.
CREATE TABLE permalinks (
    number INTEGER PRIMARY KEY AUTOINCREMENT,
    entry INTEGER NOT NULL UNIQUE REFERENCES entries(id) ON DELETE CASCADE
);
INSERT INTO permalinks(entry)
SELECT id FROM entries WHERE stamp > 0 ORDER BY stamp, id;

UPDATE entries SET content=json_set(content,'$.Number',p.number)
FROM permalinks p WHERE entries.id=p.entry;

-- Stage note keys outside the slug alphabet to avoid collisions with old numeric keys.
UPDATE entries SET slug='@'||id WHERE kind='note';
UPDATE entries SET slug=coalesce(json_extract(content,'$.Number'),'draft-'||id)
WHERE kind='note';
UPDATE entries SET content=json_set(content,'$.Slug',slug) WHERE kind='note';

UPDATE entries SET content=json_set(content,'$.Body',
    replace(json_extract(content,'$.Body'),'](/p/','](/'))
WHERE instr(json_extract(content,'$.Body'),'](/p/')>0;
UPDATE search SET body=json_extract(entries.content,'$.Body')
FROM entries WHERE search.rowid=entries.id AND instr(search.body,'](/p/')>0;
