-- REPLACE can bypass the DELETE trigger when recursive triggers are disabled.
CREATE TRIGGER rights_history_no_replace BEFORE INSERT ON rights_history
WHEN EXISTS (SELECT 1 FROM rights_history WHERE event_id = NEW.event_id)
BEGIN
    SELECT raise(ABORT, 'rights history is append-only');
END;
