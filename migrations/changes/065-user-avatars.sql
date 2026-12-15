-- A person may pick an avatar KubePhos draws from a random seed; empty keeps the initial
-- of the username. Only the seed is stored, never an image.
ALTER TABLE users ADD COLUMN avatar text NOT NULL DEFAULT ''
    CONSTRAINT users_avatar_check CHECK (avatar = '' OR avatar ~ '^[0-9a-f]{16}$');
