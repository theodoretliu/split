-- Edit tokens for splits created through the MCP server: whoever holds a
-- split's token may replace its data (see internal/splits). Only the SHA-256
-- of each token is stored.
CREATE TABLE split_edit_tokens (
  token_hash text NOT NULL PRIMARY KEY,
  split_id varchar NOT NULL REFERENCES splits (id) ON DELETE CASCADE,
  created_at datetime(6) NOT NULL
);

CREATE INDEX index_split_edit_tokens_on_split_id ON split_edit_tokens (split_id);
