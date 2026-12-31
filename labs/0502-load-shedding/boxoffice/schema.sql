-- One row per seat. A hold is just a state on that row with a deadline.
CREATE TABLE IF NOT EXISTS seats (
  event_id   int  NOT NULL,
  seat_no    int  NOT NULL,
  state      text NOT NULL DEFAULT 'free' CHECK (state IN ('free', 'held', 'sold')),
  hold_id    text,
  held_until timestamptz,
  PRIMARY KEY (event_id, seat_no)
);

-- "Best available" walks this index from the front row. Sold seats drop out.
CREATE INDEX IF NOT EXISTS seats_unsold ON seats (event_id, seat_no) WHERE state <> 'sold';

-- One row per seat sold. It has no unique constraint ON PURPOSE, so that a
-- double sale is recorded and the audit can count it. A real system should
-- have UNIQUE (event_id, seat_no) here as a last line of defence.
CREATE TABLE IF NOT EXISTS sales (
  event_id int NOT NULL,
  seat_no  int NOT NULL,
  hold_id  text NOT NULL,
  sold_at  timestamptz NOT NULL DEFAULT now()
);
