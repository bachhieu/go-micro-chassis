-- Table of brokers/inbox for PostgreSQL. Copy it into a migration of the service.
CREATE TABLE inbox (
	consumer   VARCHAR(255) NOT NULL, -- the name of the inbox
	message_id VARCHAR(255) NOT NULL,
	handled_at TIMESTAMPTZ  NOT NULL,
	PRIMARY KEY (consumer, message_id)
);
CREATE INDEX inbox_handled_at ON inbox (consumer, handled_at);
