-- Empty tables from an interrupted/partial installation have no ownership or
-- attempt history to infer. AutoMigrate can safely add their missing columns.
CREATE TABLE user_challenges (id bigserial PRIMARY KEY);
CREATE TABLE challenges (id bigserial PRIMARY KEY);
CREATE TABLE ports (id bigserial PRIMARY KEY);
