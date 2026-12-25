-- migrate:up

-- Clients keep a copy of each network's servers, server groups and
-- persistent servers. Every committed transaction that changes one of them
-- gets the network's next revision, and the controller that owns the
-- network publishes the changes in revision order.

-- One row, made once per installation of the schema.
CREATE TABLE network_state_install (
    singleton BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    install_id UUID NOT NULL DEFAULT gen_random_uuid()
);
INSERT INTO network_state_install DEFAULT VALUES;

-- The history id names one unbroken run of the database, read in the
-- transaction whose data it labels. Revisions of two runs say nothing about
-- each other, so a client drops its copy when the id changes.
-- A server process is primary for one stretch only: a failover, a switchover,
-- a restore, a major-version upgrade and a move to a new cluster each make
-- another process the primary, and a process that stops being primary must
-- restart before it can be primary again. So the primary's start time names
-- the stretch. The install id changes the history id when the schema is
-- installed again on a running server, as by the down and up migration. The
-- start time goes in as seconds since 1970, because a timestamp's text
-- depends on the session's time zone.
-- The read fails on a standby, so a transaction that lands there fails
-- instead of naming a run that is not the primary's.
-- Not covered: two primaries that accept writes at the same time; and a
-- dump restored into the running primary, which keeps both the install id
-- and the start time. Restart the primary after such a restore, or clients
-- keep copies of the lost history until their next reload.
CREATE FUNCTION network_state_history_id() RETURNS BIGINT
LANGUAGE plpgsql AS $$
BEGIN
    IF pg_is_in_recovery() THEN
        RAISE EXCEPTION 'network state history id read on a standby';
    END IF;
    RETURN (
        SELECT hashtextextended(
            i.install_id::text || '/' || extract(epoch FROM pg_postmaster_start_time())::text, 0)
        FROM public.network_state_install i
    );
END;
$$;

-- What the pulses tell clients to do with their copies. The default keeps the
-- clients of a new installation reading over HTTP.
ALTER TABLE mc_networks ADD COLUMN state_copy_mode TEXT NOT NULL DEFAULT 'off'
    CHECK (state_copy_mode IN ('off', 'sync', 'answer'));

-- A writer holds its network's row from taking a revision until it commits,
-- so the next writer of that network waits and commits after it: revisions
-- commit in order. The transaction id and start time name the transaction
-- that took the revision. The transaction decides once whether it records its
-- changes of the network, so a revision has either all of them or none.
CREATE TABLE network_state_revisions (
    mc_network_id UUID PRIMARY KEY REFERENCES mc_networks (id) ON DELETE CASCADE,
    revision BIGINT NOT NULL,
    revision_xact_id XID8 NOT NULL,
    revision_transaction_started_at TIMESTAMPTZ NOT NULL,
    revision_changes_recorded BOOLEAN NOT NULL
);

-- Kept apart from network_state_revisions so that storing it never waits for
-- a committing writer.
CREATE TABLE network_state_relayed_revisions (
    mc_network_id UUID PRIMARY KEY REFERENCES mc_networks (id) ON DELETE CASCADE,
    relayed_revision BIGINT NOT NULL
);

-- An entry names the entity only; the relay reads its current row. Entries
-- stay until the relayed revision reaches them, however old they are.
CREATE TABLE network_state_changes (
    mc_network_id UUID NOT NULL REFERENCES mc_networks (id) ON DELETE CASCADE,
    revision BIGINT NOT NULL,
    entity_kind TEXT NOT NULL CHECK (entity_kind IN ('server', 'server_group', 'persistent_server')),
    entity_id UUID NOT NULL,
    PRIMARY KEY (mc_network_id, revision, entity_kind, entity_id)
);

-- Takes this transaction's revision of the network on the first call and
-- returns it when the transaction records its changes of the network, else
-- NULL.
--
-- Only a network that a controller owns, or that has a serverhost with a
-- keep-alive in the last minute, records changes: the same rule by which a
-- controller takes a network. Nobody relays the changes of any other network,
-- and nothing would empty its log. When such a network is taken again, the
-- relay finds revisions without changes and sends the gap batch, so its
-- clients reload. The first call decides for the whole transaction, so a
-- change of owner or keep-alive between the trigger's calls cannot leave a
-- revision with part of its changes.
--
-- It also returns NULL when the network row is gone. The network delete
-- removes the network's rows and then the network in one transaction; taking
-- a revision there would insert a row that references the deleted network.
--
-- The key share lock is what the foreign keys below would take anyway, taken
-- before the revision row so that the revision row stays the last lock. Only
-- a network delete holds a lock that conflicts with it. Waiting for that
-- delete would deadlock: the delete's second sweep waits for this writer's
-- rows. NOWAIT fails the writer instead, and the rows it wrote are deleted
-- with the network anyway.
--
-- A stored row is this transaction's only when its start time matches as well
-- as its id: after a dump is restored into a new cluster, transaction ids
-- start again, and a transaction that met its own id in a restored row would
-- take no revision.
--
-- Names are schema-qualified because the functions run with the search_path
-- of whichever session writes, and a restore from pg_dump sets it empty.
CREATE FUNCTION take_network_state_revision(network_id UUID) RETURNS BIGINT
LANGUAGE plpgsql AS $$
DECLARE
    taken_revision BIGINT;
    changes_recorded BOOLEAN;
BEGIN
    SELECT n.assigned_controller_id IS NOT NULL OR EXISTS (
        SELECT 1 FROM public.serverhosts s
        WHERE s.mc_network_id = n.id
          AND s.last_keep_alive > NOW() - INTERVAL '1 minute')
    INTO changes_recorded
    FROM public.mc_networks n
    WHERE n.id = network_id
    FOR KEY SHARE OF n NOWAIT;
    IF NOT FOUND THEN
        RETURN NULL;
    END IF;

    INSERT INTO public.network_state_revisions AS existing
        (mc_network_id, revision, revision_xact_id, revision_transaction_started_at, revision_changes_recorded)
    VALUES (network_id, 1, pg_current_xact_id(), transaction_timestamp(), changes_recorded)
    ON CONFLICT (mc_network_id) DO UPDATE
        SET revision = existing.revision + 1,
            revision_xact_id = EXCLUDED.revision_xact_id,
            revision_transaction_started_at = EXCLUDED.revision_transaction_started_at,
            revision_changes_recorded = EXCLUDED.revision_changes_recorded
        WHERE existing.revision_xact_id <> EXCLUDED.revision_xact_id
            OR existing.revision_transaction_started_at <> EXCLUDED.revision_transaction_started_at
    RETURNING revision, revision_changes_recorded INTO taken_revision, changes_recorded;

    IF taken_revision IS NULL THEN
        SELECT revision, revision_changes_recorded INTO taken_revision, changes_recorded
        FROM public.network_state_revisions
        WHERE mc_network_id = network_id;
    END IF;
    IF NOT changes_recorded THEN
        RETURN NULL;
    END IF;
    RETURN taken_revision;
END;
$$;

CREATE FUNCTION record_network_state_change() RETURNS TRIGGER
LANGUAGE plpgsql AS $$
DECLARE
    changed_entity_kind TEXT := TG_ARGV[0];
    taken_revision BIGINT;
BEGIN
    IF TG_OP IN ('UPDATE', 'DELETE') THEN
        taken_revision := public.take_network_state_revision(OLD.mc_network_id);
        IF taken_revision IS NOT NULL THEN
            INSERT INTO public.network_state_changes (mc_network_id, revision, entity_kind, entity_id)
            VALUES (OLD.mc_network_id, taken_revision, changed_entity_kind, OLD.id)
            ON CONFLICT DO NOTHING;
        END IF;
    END IF;

    IF TG_OP = 'INSERT' OR (TG_OP = 'UPDATE' AND (NEW.mc_network_id, NEW.id) <> (OLD.mc_network_id, OLD.id)) THEN
        taken_revision := public.take_network_state_revision(NEW.mc_network_id);
        IF taken_revision IS NOT NULL THEN
            INSERT INTO public.network_state_changes (mc_network_id, revision, entity_kind, entity_id)
            VALUES (NEW.mc_network_id, taken_revision, changed_entity_kind, NEW.id)
            ON CONFLICT DO NOTHING;
        END IF;
    END IF;

    RETURN NULL;
END;
$$;

-- Deferred, so the revision row is locked at commit, after every other row
-- lock of the transaction. No writer can then deadlock on it against another
-- writer's row locks, and it is held only while the transaction commits.
CREATE CONSTRAINT TRIGGER servers_network_state_change
    AFTER INSERT OR UPDATE OR DELETE ON servers
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION record_network_state_change('server');

CREATE CONSTRAINT TRIGGER server_groups_network_state_change
    AFTER INSERT OR UPDATE OR DELETE ON server_groups
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION record_network_state_change('server_group');

CREATE CONSTRAINT TRIGGER persistent_servers_network_state_change
    AFTER INSERT OR UPDATE OR DELETE ON persistent_servers
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW EXECUTE FUNCTION record_network_state_change('persistent_server');

-- migrate:down

DROP TRIGGER persistent_servers_network_state_change ON persistent_servers;
DROP TRIGGER server_groups_network_state_change ON server_groups;
DROP TRIGGER servers_network_state_change ON servers;
DROP FUNCTION record_network_state_change();
DROP FUNCTION take_network_state_revision(UUID);
DROP FUNCTION network_state_history_id();
DROP TABLE network_state_changes;
DROP TABLE network_state_relayed_revisions;
DROP TABLE network_state_revisions;
DROP TABLE network_state_install;
ALTER TABLE mc_networks DROP COLUMN state_copy_mode;
