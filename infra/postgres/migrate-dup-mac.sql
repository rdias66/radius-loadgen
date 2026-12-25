-- Index for the duplicate-MAC post-auth policy (existing databases).
CREATE INDEX IF NOT EXISTS radacct_open_callingstationid
    ON radacct (callingstationid) WHERE acctstoptime IS NULL;
