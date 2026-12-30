-- The requests of a deleted user are kept without their personal data: a random label takes
-- the place of the person, the same on all of their requests.
ALTER TABLE admin_requests
    ALTER COLUMN requester_user_id DROP NOT NULL,
    DROP CONSTRAINT admin_requests_requester_user_id_fkey,
    ADD FOREIGN KEY (requester_user_id) REFERENCES users(id),
    ADD COLUMN former_requester text,
    ADD CHECK ((requester_user_id IS NULL) = (former_requester IS NOT NULL));
