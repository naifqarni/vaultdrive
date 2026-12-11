-- Who acted, as they were when they acted (docs/architecture.md, section 3a).
--
-- An organization's audit log names the actor of each event. Read live from
-- users and addresses, that name would follow the person after they left:
-- an old event would show the address and name they have now, in another
-- organization. So each event keeps the actor's first address and name as
-- they were, filled in by the trigger whichever code path wrote the event.
--
-- actor_outside marks an actor who was not in the event's tenant, such as
-- someone of a linked organization who opened a file shared with them. The
-- log shows who they are (the organization shared with them by name) but
-- not their client address, which is their own organization's to know.
ALTER TABLE audit_events ADD COLUMN actor_email TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_events ADD COLUMN actor_name TEXT NOT NULL DEFAULT '';
ALTER TABLE audit_events ADD COLUMN actor_outside INTEGER NOT NULL DEFAULT 0;

-- Events written before: only those whose actor is still in the tenant can
-- be named; the others stay unnamed rather than show a later identity.
UPDATE audit_events SET
  actor_email = COALESCE((SELECT email FROM addresses WHERE user_id = audit_events.actor_user ORDER BY ord LIMIT 1), ''),
  actor_name = COALESCE((SELECT COALESCE(NULLIF(display_name, ''), name) FROM users WHERE id = audit_events.actor_user), '')
  WHERE actor_user <> '' AND EXISTS (SELECT 1 FROM users WHERE id = audit_events.actor_user AND tenant_id = audit_events.tenant_id);

CREATE TRIGGER IF NOT EXISTS audit_events_actor AFTER INSERT ON audit_events
  WHEN NEW.actor_user <> ''
BEGIN
  UPDATE audit_events SET
    actor_email = COALESCE((SELECT email FROM addresses WHERE user_id = NEW.actor_user ORDER BY ord LIMIT 1), ''),
    actor_name = COALESCE((SELECT COALESCE(NULLIF(display_name, ''), name) FROM users WHERE id = NEW.actor_user), ''),
    actor_outside = CASE WHEN NEW.action <> 'organization.leave'
      AND EXISTS (SELECT 1 FROM users WHERE id = NEW.actor_user AND tenant_id <> NEW.tenant_id) THEN 1 ELSE 0 END
    WHERE id = NEW.id;
END;
