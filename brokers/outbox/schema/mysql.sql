-- Table of brokers/outbox for MySQL. Copy it into a migration of the service.
CREATE TABLE outbox (
	id              BIGINT       NOT NULL AUTO_INCREMENT PRIMARY KEY,
	message_id      VARCHAR(64)  NOT NULL,
	topic           VARCHAR(255) NOT NULL,
	message_key     VARCHAR(255) NOT NULL,
	headers         TEXT         NOT NULL,
	payload         LONGBLOB     NOT NULL,
	created_at      DATETIME(6)  NOT NULL,
	attempts        INT          NOT NULL DEFAULT 0,
	next_attempt_at DATETIME(6)  NOT NULL,
	last_error      VARCHAR(500) NOT NULL DEFAULT '',
	failed_at       DATETIME(6),
	sent_at         DATETIME(6), -- set only with keep, which needs it
	INDEX outbox_key (topic, message_key, id),
	-- With keep: the messages to send, and the sent ones to delete.
	INDEX outbox_unsent (sent_at, id)
) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
