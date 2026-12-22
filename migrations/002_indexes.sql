-- +goose Up
CREATE INDEX IF NOT EXISTS filtered_timeline ON entries(kind,published,stamp DESC,id DESC);
CREATE INDEX IF NOT EXISTS scheduled_jobs ON jobs(due) WHERE status='pending';
