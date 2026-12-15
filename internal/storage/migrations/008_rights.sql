CREATE TABLE rights_reviews (
    account_id INTEGER NOT NULL,
    course_id INTEGER NOT NULL,
    asset TEXT NOT NULL CHECK (asset IN ('text', 'edition', 'translation', 'audio', 'cover')),
    review TEXT NOT NULL CHECK (json_valid(review) AND json_type(review) = 'object'),
    PRIMARY KEY (account_id, course_id, asset),
    FOREIGN KEY (account_id, course_id) REFERENCES courses
) STRICT;
