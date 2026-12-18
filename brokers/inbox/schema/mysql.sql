-- Table of brokers/inbox for MySQL. Copy it into a migration of the service.
CREATE TABLE inbox (
	consumer   VARCHAR(255) NOT NULL, -- the name of the inbox
	message_id VARCHAR(255) NOT NULL,
	handled_at DATETIME(6)  NOT NULL,
	PRIMARY KEY (consumer, message_id),
	INDEX inbox_handled_at (consumer, handled_at)
) CHARACTER SET utf8mb4 COLLATE utf8mb4_bin;
