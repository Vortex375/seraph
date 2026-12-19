-- photo metadata: Capture Date (ADR 0003 semantics) and Place per
-- specs/002-ask-your-photos/data-model.md photos. All columns nullable and
-- additive only; meta_seq is the gallery seq the metadata came from, and a
-- metadata write applies only when meta_seq IS NULL OR meta_seq <= event seq.
ALTER TABLE photos
    ADD COLUMN captured_at bigint,
    ADD COLUMN captured_at_offset int,
    ADD COLUMN country_code text,
    ADD COLUMN country text,
    ADD COLUMN admin1_code text,
    ADD COLUMN admin1 text,
    ADD COLUMN locality_id bigint,
    ADD COLUMN locality text,
    ADD COLUMN meta_seq bigint;

CREATE INDEX photos_captured_at_idx ON photos (captured_at);
CREATE INDEX photos_country_code_idx ON photos (country_code);
CREATE INDEX photos_country_admin1_idx ON photos (country_code, admin1_code);
CREATE INDEX photos_locality_id_idx ON photos (locality_id);
