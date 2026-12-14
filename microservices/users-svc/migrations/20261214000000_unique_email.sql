-- One account per email address, enforced by the database: signup and updateEmail check first, but two requests at
-- the same time could both pass the check. NULL emails (none in practice) stay allowed.
DROP INDEX IF EXISTS "users_email_idx";

CREATE UNIQUE INDEX "users_email_key" ON "users"("email");
