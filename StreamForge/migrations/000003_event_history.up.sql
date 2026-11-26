CREATE TABLE event_history (
  event_id uuid PRIMARY KEY REFERENCES outbox_events(id) ON DELETE CASCADE,
  event_type text NOT NULL,
  payload jsonb NOT NULL,
  delivered_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX event_history_recent_idx ON event_history(delivered_at DESC,event_id);
