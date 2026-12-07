-- Who may chat with Angelo besides the administrators, who always may: everyone, or only
-- the users an administrator chose. Without a row, everyone may. Kept apart from the
-- connection, so that changing the model server keeps it.
CREATE TABLE assistant_access (
    id integer PRIMARY KEY CHECK (id = 1),
    everyone boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE assistant_users (
    user_id text PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE
);
