-- Table of brokers/outbox for PostgreSQL. Copy it into a migration of the service.
CREATE TABLE outbox (
	id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	message_id      VARCHAR(64)  NOT NULL,
	topic           VARCHAR(255) NOT NULL,
	message_key     VARCHAR(255) NOT NULL,
	headers         TEXT         NOT NULL,
	payload         BYTEA        NOT NULL,
	created_at      TIMESTAMPTZ  NOT NULL,
	attempts        INTEGER      NOT NULL DEFAULT 0,
	next_attempt_at TIMESTAMPTZ  NOT NULL,
	last_error      VARCHAR(500) NOT NULL DEFAULT '',
	failed_at       TIMESTAMPTZ,
	sent_at         TIMESTAMPTZ -- set only with keep, which needs it
);
CREATE INDEX outbox_key ON outbox (topic, message_key, id);
-- With keep: the messages to send, and the sent ones to delete.
CREATE INDEX outbox_unsent ON outbox (id) WHERE sent_at IS NULL;
CREATE INDEX outbox_sent ON outbox (sent_at);
