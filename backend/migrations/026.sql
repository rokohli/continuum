CREATE TABLE home_turns (
 id BIGSERIAL PRIMARY KEY,
 owner UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 question TEXT NOT NULL,
 reply JSONB NOT NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX home_turns_owner_idx ON home_turns(owner, id DESC);
