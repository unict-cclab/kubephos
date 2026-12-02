-- Angelo, the KubePhos assistant, answers through a local AI service with an
-- OpenAI-compatible API: Ollama, LM Studio or LocalAI. One connection per instance;
-- the optional API key is encrypted with the instance vault.
CREATE TABLE assistant_connection (
    id integer PRIMARY KEY CHECK (id = 1),
    provider text NOT NULL CHECK (provider IN ('ollama', 'lmstudio', 'localai')),
    base_url text NOT NULL,
    model text NOT NULL,
    key_nonce bytea,
    key_ciphertext bytea,
    enabled boolean NOT NULL DEFAULT true,
    updated_at timestamptz NOT NULL DEFAULT now(),
    CHECK ((key_nonce IS NULL) = (key_ciphertext IS NULL))
);
