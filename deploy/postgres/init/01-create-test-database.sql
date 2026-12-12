-- Runs once, when the local database volume is first created.
-- Integration tests use their own database so they never touch development data.
CREATE DATABASE outreach_test OWNER outreach;
