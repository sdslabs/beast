-- Pre-model-index schema: duplicate submissions/titles, globally unique ports,
-- no ports.server column, and globally unique (including empty) runtime IDs.
CREATE TABLE users (
 id bigserial PRIMARY KEY, name text NOT NULL, username text NOT NULL UNIQUE,
 email text UNIQUE, score bigint DEFAULT 0
);
INSERT INTO users (name, username, email, score) VALUES ('legacy', 'legacy', 'legacy@example.test', 900);
CREATE TABLE challenges (
 id bigserial PRIMARY KEY, name varchar(64) NOT NULL UNIQUE,
 format text NOT NULL, author_id bigint NOT NULL, server_deployed varchar(64),
 container_id varchar(64) CONSTRAINT challenges_container_id_key UNIQUE,
 image_id varchar(64) CONSTRAINT challenges_image_id_key UNIQUE,
 deleted_at timestamptz
);
INSERT INTO challenges (name, format, author_id, server_deployed, container_id, image_id) VALUES
 ('unbuilt-a', 'flag', 1, 'worker-a', '', 'IMAGE_NA_unbuilt-a'),
 ('unbuilt-b', 'flag', 1, 'worker-b', 'old-container', 'IMAGE_NA_unbuilt-b'),
 ('built', 'flag', 1, 'worker-c', 'real-container', 'real-image'),
 ('similar-prefix', 'flag', 1, 'worker-d', 'other-container', 'IMAGEXNAXnot-a-placeholder');
CREATE TABLE ports (
 id bigserial PRIMARY KEY, challenge_id bigint NOT NULL,
 port_no bigint NOT NULL CONSTRAINT ports_port_no_key UNIQUE
);
INSERT INTO ports (challenge_id, port_no) VALUES (1, 8080), (2, 8081);
CREATE TABLE user_challenges (
 id bigserial PRIMARY KEY, created_at timestamptz, user_id bigint, challenge_id bigint,
 tries bigint NOT NULL DEFAULT 0, solved boolean NOT NULL DEFAULT false,
 flag text, cheating boolean NOT NULL DEFAULT false
);
INSERT INTO user_challenges (created_at, user_id, challenge_id, tries, solved, flag, cheating) VALUES
 ('2020-01-01 00:00:00+00', 1, 1, 2, false, 'wrong', false),
 ('2020-01-03 00:00:00+00', 1, 1, 3, true, 'winning-flag', true),
 ('2020-01-04 00:00:00+00', 1, 1, 4, true, 'later-solve', false),
 ('2020-01-02 00:00:00+00', 1, 2, 5, false, 'first-attempt', true),
 ('2020-01-03 00:00:00+00', 1, 2, 6, false, 'later-attempt', false),
 ('2020-01-05 00:00:00+00', 1, 3, 7, true, 'single-solve', false);
CREATE TABLE notifications (
 id bigserial PRIMARY KEY, created_at timestamptz, updated_at timestamptz,
 deleted_at timestamptz, title text NOT NULL, description text NOT NULL
);
INSERT INTO notifications (title, description, deleted_at) VALUES
 ('Notice', 'first', NULL), ('Notice', 'second', NULL), ('Notice', 'history', '2020-01-01');
