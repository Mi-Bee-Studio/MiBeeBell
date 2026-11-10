-- Federation M1 (P2 design §2.3): a silence row created with the "federate"
-- flag is pushed to the configured member sites; deleting the row pushes the
-- deletion. The flag travels with the row so the delete path knows whether
-- to propagate — the operator's intent is recorded once, at creation time.
ALTER TABLE silences ADD COLUMN federated INTEGER NOT NULL DEFAULT 0;
