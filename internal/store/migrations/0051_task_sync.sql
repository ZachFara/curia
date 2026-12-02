-- The last commit of each repo's main that the done-on-merge job has read (MIT-642), so a restart reads only new commits.
CREATE TABLE repo_heads (
  repo TEXT PRIMARY KEY,
  head TEXT NOT NULL
);
