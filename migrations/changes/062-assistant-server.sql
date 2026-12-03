-- Angelo answers through LocalAI only: a service the administrator runs, or an AI server
-- KubePhos creates on Proxmox for it. A server connection keeps the address and model it
-- was created with; its API key and certificate fingerprint live in the server's encrypted
-- result artifact, so they are never copied here.
DELETE FROM assistant_connection WHERE provider <> 'localai';
ALTER TABLE assistant_connection DROP COLUMN provider;
ALTER TABLE assistant_connection ADD COLUMN server_id text REFERENCES managed_resources(id) ON DELETE CASCADE;
ALTER TABLE assistant_connection ADD CHECK (server_id IS NULL OR key_ciphertext IS NULL);
