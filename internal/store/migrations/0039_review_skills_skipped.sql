-- MIT-510: the reason an agent gave for submitting without running the review skills its repository requires.
ALTER TABLE reviews ADD COLUMN skills_skipped TEXT NOT NULL DEFAULT '';
