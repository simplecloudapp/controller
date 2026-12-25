\restrict TvFvbzRrrgvM4AhKOkgliH5EFLT4lsfwthH45XLfNvEidJIwmXrLd0hb2putZcs

-- Dumped from database version 18.4 (Debian 18.4-1.pgdg11+1)
-- Dumped by pg_dump version 18.4 (Homebrew)

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

--
-- Name: pscale_extensions; Type: SCHEMA; Schema: -; Owner: -
--

CREATE SCHEMA pscale_extensions;


--
-- Name: network_state_history_id(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.network_state_history_id() RETURNS bigint
    LANGUAGE plpgsql
    AS $$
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


--
-- Name: record_network_state_change(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.record_network_state_change() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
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


--
-- Name: server_restart_window_contains(time without time zone, time without time zone, timestamp with time zone); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.server_restart_window_contains(window_start time without time zone, window_end time without time zone, moment timestamp with time zone) RETURNS boolean
    LANGUAGE sql STABLE
    AS $$
SELECT window_start IS NULL OR CASE
    WHEN window_start < window_end THEN local_time >= window_start AND local_time < window_end
    ELSE local_time >= window_start OR local_time < window_end
END
FROM (SELECT (moment AT TIME ZONE 'Europe/Berlin')::time AS local_time) AS berlin
$$;


--
-- Name: take_network_state_revision(uuid); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.take_network_state_revision(network_id uuid) RETURNS bigint
    LANGUAGE plpgsql
    AS $$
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


SET default_tablespace = '';

SET default_table_access_method = heap;

--
-- Name: account; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.account (
    id text NOT NULL,
    "accountId" text NOT NULL,
    "providerId" text NOT NULL,
    "userId" text NOT NULL,
    "accessToken" text,
    "refreshToken" text,
    "idToken" text,
    "accessTokenExpiresAt" timestamp with time zone,
    "refreshTokenExpiresAt" timestamp with time zone,
    scope text,
    password text,
    "createdAt" timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    "updatedAt" timestamp with time zone NOT NULL
);


--
-- Name: audit_events; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.audit_events (
    id uuid NOT NULL,
    network_id uuid NOT NULL,
    occurred_at timestamp with time zone NOT NULL,
    actor_type text NOT NULL,
    actor_id text NOT NULL,
    actor_name text,
    action text NOT NULL,
    resource_type text NOT NULL,
    resource_id text NOT NULL,
    resource_name text,
    changes jsonb,
    request_id text DEFAULT ''::text NOT NULL,
    client_ip inet,
    CONSTRAINT audit_events_actor_type_check CHECK ((actor_type = ANY (ARRAY['user'::text, 'api_key'::text])))
);


--
-- Name: blueprints; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.blueprints (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    name text NOT NULL,
    configurator text NOT NULL,
    minecraft_version text NOT NULL,
    server_url text NOT NULL,
    server_software text NOT NULL,
    software_version text NOT NULL,
    runtime_config jsonb DEFAULT '{}'::jsonb NOT NULL,
    workflow_steps text[] DEFAULT '{}'::text[] NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: controllers; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.controllers (
    id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: deviceCode; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public."deviceCode" (
    id text NOT NULL,
    "deviceCode" text NOT NULL,
    "userCode" text NOT NULL,
    "userId" text,
    "expiresAt" timestamp with time zone NOT NULL,
    status text NOT NULL,
    "lastPolledAt" timestamp with time zone,
    "pollingInterval" integer,
    "clientId" text,
    scope text
);


--
-- Name: global_players; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.global_players (
    id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: invitation; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.invitation (
    id text NOT NULL,
    "organizationId" text NOT NULL,
    email text NOT NULL,
    role text,
    status text NOT NULL,
    "expiresAt" timestamp with time zone NOT NULL,
    "createdAt" timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    "inviterId" text NOT NULL
);


--
-- Name: jwks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.jwks (
    id text NOT NULL,
    "publicKey" text NOT NULL,
    "privateKey" text NOT NULL,
    "createdAt" timestamp with time zone NOT NULL,
    "expiresAt" timestamp with time zone
);


--
-- Name: leader_election; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.leader_election (
    id integer DEFAULT 1 NOT NULL,
    leader_id character varying(255) NOT NULL,
    lease_expires timestamp with time zone NOT NULL,
    last_heartbeat timestamp with time zone NOT NULL,
    leader_transitions integer DEFAULT 0
);


--
-- Name: manual_server_starts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.manual_server_starts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    server_group_id uuid NOT NULL,
    status text DEFAULT 'pending'::text NOT NULL,
    failure_reason text,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: mc_network_passwords; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mc_network_passwords (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    password_hash text NOT NULL,
    name text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    active boolean DEFAULT true NOT NULL,
    password_sha256 bytea
);


--
-- Name: mc_networks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mc_networks (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    assigned_controller_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    display_name text,
    state_copy_mode text DEFAULT 'off'::text NOT NULL,
    CONSTRAINT mc_networks_state_copy_mode_check CHECK ((state_copy_mode = ANY (ARRAY['off'::text, 'sync'::text, 'answer'::text])))
);


--
-- Name: member; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.member (
    id text NOT NULL,
    "organizationId" text NOT NULL,
    "userId" text NOT NULL,
    role text NOT NULL,
    "createdAt" timestamp with time zone NOT NULL
);


--
-- Name: network_encryption_keys; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.network_encryption_keys (
    mc_network_id uuid NOT NULL,
    public_key_pem text NOT NULL,
    key_fingerprint text NOT NULL,
    generated_by_serverhost_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: network_environment_variables; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.network_environment_variables (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    variable_key text NOT NULL,
    encrypted_value text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: network_players; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.network_players (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    network_id uuid NOT NULL,
    player_id uuid NOT NULL,
    first_seen timestamp with time zone DEFAULT now() NOT NULL,
    last_seen timestamp with time zone DEFAULT now() NOT NULL,
    online_time_seconds bigint DEFAULT 0 NOT NULL,
    properties jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    client_version integer,
    CONSTRAINT network_players_online_time_seconds_check CHECK ((online_time_seconds >= 0))
);


--
-- Name: network_secrets; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.network_secrets (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    secret_key text NOT NULL,
    encrypted_value text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: network_state_changes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.network_state_changes (
    mc_network_id uuid NOT NULL,
    revision bigint NOT NULL,
    entity_kind text NOT NULL,
    entity_id uuid NOT NULL,
    CONSTRAINT network_state_changes_entity_kind_check CHECK ((entity_kind = ANY (ARRAY['server'::text, 'server_group'::text, 'persistent_server'::text])))
);


--
-- Name: network_state_install; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.network_state_install (
    singleton boolean DEFAULT true NOT NULL,
    install_id uuid DEFAULT gen_random_uuid() NOT NULL,
    CONSTRAINT network_state_install_singleton_check CHECK (singleton)
);


--
-- Name: network_state_relayed_revisions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.network_state_relayed_revisions (
    mc_network_id uuid NOT NULL,
    relayed_revision bigint NOT NULL
);


--
-- Name: network_state_revisions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.network_state_revisions (
    mc_network_id uuid NOT NULL,
    revision bigint NOT NULL,
    revision_xact_id xid8 NOT NULL,
    revision_transaction_started_at timestamp with time zone NOT NULL,
    revision_changes_recorded boolean NOT NULL
);


--
-- Name: organization; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization (
    id text NOT NULL,
    name text NOT NULL,
    slug text NOT NULL,
    logo text,
    "createdAt" timestamp with time zone NOT NULL,
    metadata text
);


--
-- Name: organizationRole; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public."organizationRole" (
    id text NOT NULL,
    "organizationId" text NOT NULL,
    role text NOT NULL,
    permission text NOT NULL,
    "createdAt" timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    "updatedAt" timestamp with time zone
);


--
-- Name: passkey; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.passkey (
    id text NOT NULL,
    name text,
    "publicKey" text NOT NULL,
    "userId" text NOT NULL,
    "credentialID" text NOT NULL,
    counter integer NOT NULL,
    "deviceType" text NOT NULL,
    "backedUp" boolean NOT NULL,
    transports text,
    "createdAt" timestamp with time zone,
    aaguid text
);


--
-- Name: passkey_old; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.passkey_old (
    id text CONSTRAINT passkey_id_not_null NOT NULL,
    name text,
    "publicKey" text CONSTRAINT "passkey_publicKey_not_null" NOT NULL,
    "userId" text CONSTRAINT "passkey_userId_not_null" NOT NULL,
    "credentialID" text CONSTRAINT "passkey_credentialID_not_null" NOT NULL,
    counter integer CONSTRAINT passkey_counter_not_null NOT NULL,
    "deviceType" text CONSTRAINT "passkey_deviceType_not_null" NOT NULL,
    "backedUp" boolean CONSTRAINT "passkey_backedUp_not_null" NOT NULL,
    transports text,
    "createdAt" timestamp with time zone,
    aaguid text
);


--
-- Name: pending_signup; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.pending_signup (
    id text NOT NULL,
    email text NOT NULL,
    name text NOT NULL,
    "expiresAt" timestamp with time zone NOT NULL
);


--
-- Name: persistent_servers; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.persistent_servers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    name text NOT NULL,
    type text NOT NULL,
    min_memory integer NOT NULL,
    max_memory integer NOT NULL,
    max_players integer NOT NULL,
    tags text[] DEFAULT '{}'::text[] NOT NULL,
    properties jsonb DEFAULT '{}'::jsonb NOT NULL,
    serverhost_id uuid,
    workflows_config jsonb DEFAULT '{}'::jsonb NOT NULL,
    source_type text NOT NULL,
    blueprint_id uuid,
    image text,
    active boolean DEFAULT true NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    priority integer DEFAULT 0 NOT NULL,
    CONSTRAINT server_groups_source_check CHECK ((((source_type = 'blueprint'::text) AND (blueprint_id IS NOT NULL)) OR ((source_type = 'image'::text) AND (image IS NOT NULL))))
);


--
-- Name: platformSettings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public."platformSettings" (
    id text NOT NULL,
    "waitlistEnabled" boolean DEFAULT true NOT NULL,
    "updatedAt" timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT "platformSettings_id_check" CHECK ((id = 'global'::text))
);


--
-- Name: player_client_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.player_client_settings (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    session_id uuid NOT NULL,
    chat_mode character varying(20) DEFAULT 'ENABLED'::character varying NOT NULL,
    locale character varying(10),
    main_hand character varying(10) DEFAULT 'RIGHT'::character varying NOT NULL,
    view_distance integer,
    chat_colors boolean DEFAULT true NOT NULL,
    client_listing_allowed boolean DEFAULT true NOT NULL,
    skin_parts jsonb DEFAULT '[]'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT player_client_settings_chat_mode_check CHECK (((chat_mode)::text = ANY (ARRAY[('ENABLED'::character varying)::text, ('COMMANDS_ONLY'::character varying)::text, ('HIDDEN'::character varying)::text]))),
    CONSTRAINT player_client_settings_main_hand_check CHECK (((main_hand)::text = ANY (ARRAY[('LEFT'::character varying)::text, ('RIGHT'::character varying)::text]))),
    CONSTRAINT player_client_settings_view_distance_check CHECK (((view_distance IS NULL) OR ((view_distance >= 2) AND (view_distance <= 32))))
);


--
-- Name: player_profiles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.player_profiles (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    player_id uuid NOT NULL,
    name character varying(16) NOT NULL,
    texture text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    network_id uuid,
    CONSTRAINT player_profiles_name_check CHECK (((length((name)::text) >= 1) AND (length((name)::text) <= 16)))
);


--
-- Name: player_sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.player_sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    network_id uuid NOT NULL,
    player_id uuid NOT NULL,
    address_hash character varying(64),
    client_version integer,
    online_mode boolean DEFAULT true NOT NULL,
    login_time timestamp with time zone DEFAULT now() NOT NULL,
    logout_time timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT player_sessions_logout_after_login CHECK (((logout_time IS NULL) OR (logout_time >= login_time)))
);


--
-- Name: plugin_assignments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.plugin_assignments (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    plugin_id uuid NOT NULL,
    server_group_id uuid,
    persistent_server_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    version text,
    required boolean DEFAULT false NOT NULL,
    CONSTRAINT plugin_assignments_target_check CHECK ((((server_group_id IS NOT NULL) AND (persistent_server_id IS NULL)) OR ((server_group_id IS NULL) AND (persistent_server_id IS NOT NULL))))
);


--
-- Name: plugin_collection_assignments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.plugin_collection_assignments (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    plugin_collection_id uuid NOT NULL,
    server_group_id uuid,
    persistent_server_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT plugin_collection_assignments_target_check CHECK ((((server_group_id IS NOT NULL) AND (persistent_server_id IS NULL)) OR ((server_group_id IS NULL) AND (persistent_server_id IS NOT NULL))))
);


--
-- Name: plugin_collection_plugins; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.plugin_collection_plugins (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    plugin_collection_id uuid NOT NULL,
    plugin_id uuid NOT NULL,
    version text,
    required boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: plugin_collections; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.plugin_collections (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    name text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: plugins; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.plugins (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    name text NOT NULL,
    source_type text NOT NULL,
    source_value text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: rolling_restarts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rolling_restarts (
    mc_network_id uuid NOT NULL,
    server_group_id uuid NOT NULL,
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    started_at timestamp with time zone NOT NULL
);


--
-- Name: schema_migrations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.schema_migrations (
    version character varying NOT NULL
);


--
-- Name: server_groups; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.server_groups (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    name text NOT NULL,
    type text NOT NULL,
    min_memory integer NOT NULL,
    max_memory integer NOT NULL,
    max_players integer NOT NULL,
    tags text[] DEFAULT '{}'::text[] NOT NULL,
    properties jsonb DEFAULT '{}'::jsonb NOT NULL,
    deployment_strategy text NOT NULL,
    deployment_config jsonb DEFAULT '{}'::jsonb NOT NULL,
    scaling_config jsonb DEFAULT '{}'::jsonb NOT NULL,
    workflows_config jsonb DEFAULT '{}'::jsonb NOT NULL,
    source_type text NOT NULL,
    blueprint_id uuid,
    image text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    active boolean DEFAULT true NOT NULL,
    priority integer DEFAULT 0 NOT NULL,
    CONSTRAINT server_groups_source_check CHECK ((((source_type = 'blueprint'::text) AND (blueprint_id IS NOT NULL)) OR ((source_type = 'image'::text) AND (image IS NOT NULL))))
);


--
-- Name: server_restart_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.server_restart_requests (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    name text NOT NULL,
    cutoff timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    cancelled_at timestamp with time zone,
    completed_at timestamp with time zone,
    excluded_network_ids uuid[] DEFAULT '{}'::uuid[] NOT NULL,
    window_start time without time zone DEFAULT '00:00:00'::time without time zone,
    window_end time without time zone DEFAULT '06:00:00'::time without time zone,
    CONSTRAINT server_restart_requests_cutoff_check CHECK ((cutoff <= created_at)),
    CONSTRAINT server_restart_requests_excluded_network_ids_check CHECK ((array_position(excluded_network_ids, NULL::uuid) IS NULL)),
    CONSTRAINT server_restart_requests_name_check CHECK ((btrim(name) <> ''::text)),
    CONSTRAINT server_restart_requests_window_bounds_check CHECK (((window_start <> window_end) AND (window_start < '24:00:00'::time without time zone) AND (window_end < '24:00:00'::time without time zone))),
    CONSTRAINT server_restart_requests_window_pair_check CHECK (((window_start IS NULL) = (window_end IS NULL)))
);


--
-- Name: serverhosts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.serverhosts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    host_name text NOT NULL,
    maximum_memory integer NOT NULL,
    last_keep_alive timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deactivated_at timestamp with time zone,
    started_at timestamp with time zone,
    version text,
    targeted_version text,
    auto_update_targeted_version boolean DEFAULT true NOT NULL,
    serverhost_gateway_slug text NOT NULL,
    serverhost_gateway_last_connected_at timestamp with time zone,
    serverhost_access_mode text DEFAULT 'MANAGED_GATEWAY'::text NOT NULL,
    serverhost_custom_url text,
    installed_java_versions integer[] DEFAULT '{}'::integer[] NOT NULL,
    total_memory_bytes bigint,
    total_disk_space_bytes bigint,
    available_disk_space_bytes bigint,
    operating_system text,
    operating_system_version text,
    architecture text,
    CONSTRAINT serverhosts_access_mode_check CHECK ((serverhost_access_mode = ANY (ARRAY['MANAGED_GATEWAY'::text, 'CUSTOM_DIRECT'::text]))),
    CONSTRAINT serverhosts_available_disk_space_bytes_check CHECK (((available_disk_space_bytes IS NULL) OR (available_disk_space_bytes >= 0))),
    CONSTRAINT serverhosts_available_disk_within_total_check CHECK (((available_disk_space_bytes IS NULL) OR (total_disk_space_bytes IS NULL) OR (available_disk_space_bytes <= total_disk_space_bytes))),
    CONSTRAINT serverhosts_custom_url_required_check CHECK (((serverhost_access_mode <> 'CUSTOM_DIRECT'::text) OR ((serverhost_custom_url IS NOT NULL) AND (length(TRIM(BOTH FROM serverhost_custom_url)) > 0)))),
    CONSTRAINT serverhosts_gateway_slug_format CHECK ((serverhost_gateway_slug ~ '^[a-z0-9-]+$'::text)),
    CONSTRAINT serverhosts_total_disk_space_bytes_check CHECK (((total_disk_space_bytes IS NULL) OR (total_disk_space_bytes > 0))),
    CONSTRAINT serverhosts_total_memory_bytes_check CHECK (((total_memory_bytes IS NULL) OR (total_memory_bytes > 0)))
);


--
-- Name: servers; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.servers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    mc_network_id uuid NOT NULL,
    server_group_id uuid,
    persistent_server_id uuid,
    serverhost_id uuid,
    numerical_id integer NOT NULL,
    ip text,
    port bigint,
    min_memory bigint NOT NULL,
    max_memory bigint NOT NULL,
    max_players bigint NOT NULL,
    properties jsonb DEFAULT '{}'::jsonb NOT NULL,
    state text DEFAULT 'PREPARING'::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    last_activity timestamp with time zone,
    cloud_api_version text,
    CONSTRAINT servers_parent_check CHECK ((((server_group_id IS NOT NULL) AND (persistent_server_id IS NULL)) OR ((server_group_id IS NULL) AND (persistent_server_id IS NOT NULL))))
);


--
-- Name: server_restart_instances; Type: VIEW; Schema: public; Owner: -
--

CREATE VIEW public.server_restart_instances AS
 SELECT servers.id,
    servers.mc_network_id,
    servers.created_at,
    servers.state,
    ((mc_networks.assigned_controller_id IS NOT NULL) AND (serverhosts.id IS NOT NULL) AND (serverhosts.deactivated_at IS NULL) AND (serverhosts.last_keep_alive > (now() - '00:01:00'::interval))) AS reachable
   FROM ((public.servers
     JOIN public.mc_networks ON ((mc_networks.id = servers.mc_network_id)))
     LEFT JOIN public.serverhosts ON ((serverhosts.id = servers.serverhost_id)))
  WHERE ((servers.state = ANY (ARRAY['STARTING'::text, 'AVAILABLE'::text, 'INGAME'::text, 'STOPPING'::text])) AND ((mc_networks.assigned_controller_id IS NOT NULL) OR (EXISTS ( SELECT 1
           FROM public.serverhosts host
          WHERE ((host.mc_network_id = mc_networks.id) AND (host.last_keep_alive > (now() - '01:00:00'::interval)))))));


--
-- Name: session; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.session (
    id text NOT NULL,
    "expiresAt" timestamp with time zone NOT NULL,
    token text NOT NULL,
    "createdAt" timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    "updatedAt" timestamp with time zone NOT NULL,
    "ipAddress" text,
    "userAgent" text,
    "userId" text NOT NULL,
    "activeOrganizationId" text,
    "impersonatedBy" text
);


--
-- Name: user; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public."user" (
    id text NOT NULL,
    name text NOT NULL,
    email text NOT NULL,
    "emailVerified" boolean NOT NULL,
    image text,
    "createdAt" timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    "updatedAt" timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    role text,
    banned boolean,
    "banReason" text,
    "banExpires" timestamp with time zone,
    "isApproved" boolean,
    "shadowBanned" boolean,
    "shadowBanReason" text,
    "primaryOrganizationId" text,
    "hiddenOrganizationIds" text,
    "acceptedTermsVersion" text,
    "acceptedPrivacyVersion" text,
    "legalAcceptedAt" timestamp with time zone,
    "lastIpAddress" text,
    "lastIpAddressSeenAt" timestamp with time zone,
    "lastUserAgent" text,
    "lastIpCountryCode" text
);


--
-- Name: userIpAddress; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public."userIpAddress" (
    id text NOT NULL,
    "userId" text NOT NULL,
    "ipAddress" text NOT NULL,
    "firstSeenAt" timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    "lastSeenAt" timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    "seenCount" integer DEFAULT 1 NOT NULL,
    "lastUserAgent" text,
    "countryCode" text
);


--
-- Name: verification; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.verification (
    id text NOT NULL,
    identifier text NOT NULL,
    value text NOT NULL,
    "expiresAt" timestamp with time zone NOT NULL,
    "createdAt" timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    "updatedAt" timestamp with time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);


--
-- Name: account account_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account
    ADD CONSTRAINT account_pkey PRIMARY KEY (id);


--
-- Name: audit_events audit_events_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.audit_events
    ADD CONSTRAINT audit_events_pkey PRIMARY KEY (id);


--
-- Name: blueprints blueprints_id_mc_network_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.blueprints
    ADD CONSTRAINT blueprints_id_mc_network_id_key UNIQUE (id, mc_network_id);


--
-- Name: blueprints blueprints_mc_network_id_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.blueprints
    ADD CONSTRAINT blueprints_mc_network_id_name_key UNIQUE (mc_network_id, name);


--
-- Name: blueprints blueprints_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.blueprints
    ADD CONSTRAINT blueprints_pkey PRIMARY KEY (id);


--
-- Name: controllers controllers_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.controllers
    ADD CONSTRAINT controllers_pkey PRIMARY KEY (id);


--
-- Name: deviceCode deviceCode_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public."deviceCode"
    ADD CONSTRAINT "deviceCode_pkey" PRIMARY KEY (id);


--
-- Name: global_players global_players_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.global_players
    ADD CONSTRAINT global_players_pkey PRIMARY KEY (id);


--
-- Name: invitation invitation_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.invitation
    ADD CONSTRAINT invitation_pkey PRIMARY KEY (id);


--
-- Name: jwks jwks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.jwks
    ADD CONSTRAINT jwks_pkey PRIMARY KEY (id);


--
-- Name: leader_election leader_election_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.leader_election
    ADD CONSTRAINT leader_election_pkey PRIMARY KEY (id);


--
-- Name: manual_server_starts manual_server_starts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.manual_server_starts
    ADD CONSTRAINT manual_server_starts_pkey PRIMARY KEY (id);


--
-- Name: mc_network_passwords mc_network_passwords_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mc_network_passwords
    ADD CONSTRAINT mc_network_passwords_pkey PRIMARY KEY (id);


--
-- Name: mc_networks mc_networks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mc_networks
    ADD CONSTRAINT mc_networks_pkey PRIMARY KEY (id);


--
-- Name: member member_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.member
    ADD CONSTRAINT member_pkey PRIMARY KEY (id);


--
-- Name: network_encryption_keys network_encryption_keys_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_encryption_keys
    ADD CONSTRAINT network_encryption_keys_pkey PRIMARY KEY (mc_network_id);


--
-- Name: network_environment_variables network_environment_variables_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_environment_variables
    ADD CONSTRAINT network_environment_variables_pkey PRIMARY KEY (id);


--
-- Name: network_players network_players_network_player_unique; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_players
    ADD CONSTRAINT network_players_network_player_unique UNIQUE (network_id, player_id);


--
-- Name: network_players network_players_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_players
    ADD CONSTRAINT network_players_pkey PRIMARY KEY (id);


--
-- Name: network_secrets network_secrets_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_secrets
    ADD CONSTRAINT network_secrets_pkey PRIMARY KEY (id);


--
-- Name: network_state_changes network_state_changes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_state_changes
    ADD CONSTRAINT network_state_changes_pkey PRIMARY KEY (mc_network_id, revision, entity_kind, entity_id);


--
-- Name: network_state_install network_state_install_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_state_install
    ADD CONSTRAINT network_state_install_pkey PRIMARY KEY (singleton);


--
-- Name: network_state_relayed_revisions network_state_relayed_revisions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_state_relayed_revisions
    ADD CONSTRAINT network_state_relayed_revisions_pkey PRIMARY KEY (mc_network_id);


--
-- Name: network_state_revisions network_state_revisions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_state_revisions
    ADD CONSTRAINT network_state_revisions_pkey PRIMARY KEY (mc_network_id);


--
-- Name: organizationRole organizationRole_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public."organizationRole"
    ADD CONSTRAINT "organizationRole_pkey" PRIMARY KEY (id);


--
-- Name: organization organization_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization
    ADD CONSTRAINT organization_pkey PRIMARY KEY (id);


--
-- Name: organization organization_slug_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization
    ADD CONSTRAINT organization_slug_key UNIQUE (slug);


--
-- Name: passkey_old passkey_old_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.passkey_old
    ADD CONSTRAINT passkey_old_pkey PRIMARY KEY (id);


--
-- Name: passkey passkey_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.passkey
    ADD CONSTRAINT passkey_pkey PRIMARY KEY (id);


--
-- Name: pending_signup pending_signup_email_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.pending_signup
    ADD CONSTRAINT pending_signup_email_key UNIQUE (email);


--
-- Name: pending_signup pending_signup_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.pending_signup
    ADD CONSTRAINT pending_signup_pkey PRIMARY KEY (id);


--
-- Name: persistent_servers persistent_servers_id_mc_network_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.persistent_servers
    ADD CONSTRAINT persistent_servers_id_mc_network_id_key UNIQUE (id, mc_network_id);


--
-- Name: persistent_servers persistent_servers_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.persistent_servers
    ADD CONSTRAINT persistent_servers_pkey PRIMARY KEY (id);


--
-- Name: platformSettings platformSettings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public."platformSettings"
    ADD CONSTRAINT "platformSettings_pkey" PRIMARY KEY (id);


--
-- Name: player_client_settings player_client_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.player_client_settings
    ADD CONSTRAINT player_client_settings_pkey PRIMARY KEY (id);


--
-- Name: player_client_settings player_client_settings_session_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.player_client_settings
    ADD CONSTRAINT player_client_settings_session_id_key UNIQUE (session_id);


--
-- Name: player_profiles player_profiles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.player_profiles
    ADD CONSTRAINT player_profiles_pkey PRIMARY KEY (id);


--
-- Name: player_sessions player_sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.player_sessions
    ADD CONSTRAINT player_sessions_pkey PRIMARY KEY (id);


--
-- Name: plugin_assignments plugin_assignments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_assignments
    ADD CONSTRAINT plugin_assignments_pkey PRIMARY KEY (id);


--
-- Name: plugin_assignments plugin_assignments_plugin_id_persistent_server_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_assignments
    ADD CONSTRAINT plugin_assignments_plugin_id_persistent_server_id_key UNIQUE (plugin_id, persistent_server_id);


--
-- Name: plugin_assignments plugin_assignments_plugin_id_server_group_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_assignments
    ADD CONSTRAINT plugin_assignments_plugin_id_server_group_id_key UNIQUE (plugin_id, server_group_id);


--
-- Name: plugin_collection_assignments plugin_collection_assignments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_assignments
    ADD CONSTRAINT plugin_collection_assignments_pkey PRIMARY KEY (id);


--
-- Name: plugin_collection_assignments plugin_collection_assignments_plugin_collection_id_persiste_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_assignments
    ADD CONSTRAINT plugin_collection_assignments_plugin_collection_id_persiste_key UNIQUE (plugin_collection_id, persistent_server_id);


--
-- Name: plugin_collection_assignments plugin_collection_assignments_plugin_collection_id_server_g_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_assignments
    ADD CONSTRAINT plugin_collection_assignments_plugin_collection_id_server_g_key UNIQUE (plugin_collection_id, server_group_id);


--
-- Name: plugin_collection_plugins plugin_collection_plugins_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_plugins
    ADD CONSTRAINT plugin_collection_plugins_pkey PRIMARY KEY (id);


--
-- Name: plugin_collection_plugins plugin_collection_plugins_plugin_collection_id_plugin_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_plugins
    ADD CONSTRAINT plugin_collection_plugins_plugin_collection_id_plugin_id_key UNIQUE (plugin_collection_id, plugin_id);


--
-- Name: plugin_collections plugin_collections_id_mc_network_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collections
    ADD CONSTRAINT plugin_collections_id_mc_network_id_key UNIQUE (id, mc_network_id);


--
-- Name: plugin_collections plugin_collections_mc_network_id_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collections
    ADD CONSTRAINT plugin_collections_mc_network_id_name_key UNIQUE (mc_network_id, name);


--
-- Name: plugin_collections plugin_collections_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collections
    ADD CONSTRAINT plugin_collections_pkey PRIMARY KEY (id);


--
-- Name: plugins plugins_id_mc_network_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugins
    ADD CONSTRAINT plugins_id_mc_network_id_key UNIQUE (id, mc_network_id);


--
-- Name: plugins plugins_mc_network_id_name_source_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugins
    ADD CONSTRAINT plugins_mc_network_id_name_source_key UNIQUE (mc_network_id, name, source_type, source_value);


--
-- Name: plugins plugins_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugins
    ADD CONSTRAINT plugins_pkey PRIMARY KEY (id);


--
-- Name: rolling_restarts rolling_restarts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rolling_restarts
    ADD CONSTRAINT rolling_restarts_pkey PRIMARY KEY (mc_network_id, server_group_id);


--
-- Name: server_restart_requests server_restart_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.server_restart_requests
    ADD CONSTRAINT server_restart_requests_pkey PRIMARY KEY (id);


--
-- Name: schema_migrations schema_migrations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.schema_migrations
    ADD CONSTRAINT schema_migrations_pkey PRIMARY KEY (version);


--
-- Name: server_groups server_groups_id_mc_network_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.server_groups
    ADD CONSTRAINT server_groups_id_mc_network_id_key UNIQUE (id, mc_network_id);


--
-- Name: server_groups server_groups_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.server_groups
    ADD CONSTRAINT server_groups_pkey PRIMARY KEY (id);


--
-- Name: serverhosts serverhosts_id_mc_network_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.serverhosts
    ADD CONSTRAINT serverhosts_id_mc_network_id_key UNIQUE (id, mc_network_id);


--
-- Name: serverhosts serverhosts_mc_network_id_gateway_slug_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.serverhosts
    ADD CONSTRAINT serverhosts_mc_network_id_gateway_slug_key UNIQUE (mc_network_id, serverhost_gateway_slug);


--
-- Name: serverhosts serverhosts_mc_network_id_host_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.serverhosts
    ADD CONSTRAINT serverhosts_mc_network_id_host_name_key UNIQUE (mc_network_id, host_name);


--
-- Name: serverhosts serverhosts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.serverhosts
    ADD CONSTRAINT serverhosts_pkey PRIMARY KEY (id);


--
-- Name: servers servers_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.servers
    ADD CONSTRAINT servers_pkey PRIMARY KEY (id);


--
-- Name: session session_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.session
    ADD CONSTRAINT session_pkey PRIMARY KEY (id);


--
-- Name: session session_token_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.session
    ADD CONSTRAINT session_token_key UNIQUE (token);


--
-- Name: network_environment_variables uq_network_environment_variables_network_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_environment_variables
    ADD CONSTRAINT uq_network_environment_variables_network_key UNIQUE (mc_network_id, variable_key);


--
-- Name: network_secrets uq_network_secrets_network_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_secrets
    ADD CONSTRAINT uq_network_secrets_network_key UNIQUE (mc_network_id, secret_key);


--
-- Name: userIpAddress userIpAddress_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public."userIpAddress"
    ADD CONSTRAINT "userIpAddress_pkey" PRIMARY KEY (id);


--
-- Name: user user_email_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public."user"
    ADD CONSTRAINT user_email_key UNIQUE (email);


--
-- Name: user user_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public."user"
    ADD CONSTRAINT user_pkey PRIMARY KEY (id);


--
-- Name: verification verification_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.verification
    ADD CONSTRAINT verification_pkey PRIMARY KEY (id);


--
-- Name: account_userId_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "account_userId_idx" ON public.account USING btree ("userId");


--
-- Name: idx_audit_events_network_occurred_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_audit_events_network_occurred_at ON public.audit_events USING btree (network_id, occurred_at DESC, id DESC);


--
-- Name: idx_audit_events_occurred_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_audit_events_occurred_at ON public.audit_events USING btree (occurred_at);


--
-- Name: idx_blueprints_mc_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_blueprints_mc_network_id ON public.blueprints USING btree (mc_network_id);


--
-- Name: idx_blueprints_name; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_blueprints_name ON public.blueprints USING btree (name);


--
-- Name: idx_leader_election_lease_expires; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_leader_election_lease_expires ON public.leader_election USING btree (lease_expires);


--
-- Name: idx_manual_server_starts_network_group_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_manual_server_starts_network_group_created ON public.manual_server_starts USING btree (mc_network_id, server_group_id, created_at);


--
-- Name: idx_mc_network_passwords_mc_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_mc_network_passwords_mc_network_id ON public.mc_network_passwords USING btree (mc_network_id);


--
-- Name: idx_mc_networks_assigned_controller_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_mc_networks_assigned_controller_id ON public.mc_networks USING btree (assigned_controller_id);


--
-- Name: idx_network_environment_variables_network; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_network_environment_variables_network ON public.network_environment_variables USING btree (mc_network_id);


--
-- Name: idx_network_players_first_seen; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_network_players_first_seen ON public.network_players USING btree (network_id, first_seen DESC);


--
-- Name: idx_network_players_last_seen; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_network_players_last_seen ON public.network_players USING btree (network_id, last_seen DESC);


--
-- Name: idx_network_players_online_time; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_network_players_online_time ON public.network_players USING btree (network_id, online_time_seconds DESC);


--
-- Name: idx_network_players_player_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_network_players_player_id ON public.network_players USING btree (player_id);


--
-- Name: idx_network_players_properties; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_network_players_properties ON public.network_players USING gin (properties);


--
-- Name: idx_network_secrets_network; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_network_secrets_network ON public.network_secrets USING btree (mc_network_id);


--
-- Name: idx_persistent_servers_active; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_persistent_servers_active ON public.persistent_servers USING btree (active);


--
-- Name: idx_persistent_servers_blueprint_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_persistent_servers_blueprint_id ON public.persistent_servers USING btree (blueprint_id);


--
-- Name: idx_persistent_servers_mc_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_persistent_servers_mc_network_id ON public.persistent_servers USING btree (mc_network_id);


--
-- Name: idx_persistent_servers_name; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_persistent_servers_name ON public.persistent_servers USING btree (name);


--
-- Name: idx_persistent_servers_serverhost_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_persistent_servers_serverhost_id ON public.persistent_servers USING btree (serverhost_id);


--
-- Name: idx_persistent_servers_tags; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_persistent_servers_tags ON public.persistent_servers USING gin (tags);


--
-- Name: idx_persistent_servers_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_persistent_servers_type ON public.persistent_servers USING btree (type);


--
-- Name: idx_player_profiles_latest; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_player_profiles_latest ON public.player_profiles USING btree (player_id, created_at DESC);


--
-- Name: idx_player_profiles_name_lower; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_player_profiles_name_lower ON public.player_profiles USING btree (lower((name)::text));


--
-- Name: idx_player_profiles_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_player_profiles_network_id ON public.player_profiles USING btree (network_id) WHERE (network_id IS NOT NULL);


--
-- Name: idx_player_profiles_player_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_player_profiles_player_id ON public.player_profiles USING btree (player_id);


--
-- Name: idx_player_sessions_active; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_player_sessions_active ON public.player_sessions USING btree (network_id, player_id) WHERE (logout_time IS NULL);


--
-- Name: idx_player_sessions_history; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_player_sessions_history ON public.player_sessions USING btree (network_id, player_id, login_time DESC);


--
-- Name: idx_player_sessions_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_player_sessions_network_id ON public.player_sessions USING btree (network_id);


--
-- Name: idx_player_sessions_player_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_player_sessions_player_id ON public.player_sessions USING btree (player_id);


--
-- Name: idx_plugin_assignments_mc_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_assignments_mc_network_id ON public.plugin_assignments USING btree (mc_network_id);


--
-- Name: idx_plugin_assignments_persistent_server_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_assignments_persistent_server_id ON public.plugin_assignments USING btree (persistent_server_id);


--
-- Name: idx_plugin_assignments_plugin_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_assignments_plugin_id ON public.plugin_assignments USING btree (plugin_id);


--
-- Name: idx_plugin_assignments_server_group_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_assignments_server_group_id ON public.plugin_assignments USING btree (server_group_id);


--
-- Name: idx_plugin_collection_assignments_mc_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_collection_assignments_mc_network_id ON public.plugin_collection_assignments USING btree (mc_network_id);


--
-- Name: idx_plugin_collection_assignments_persistent_server_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_collection_assignments_persistent_server_id ON public.plugin_collection_assignments USING btree (persistent_server_id);


--
-- Name: idx_plugin_collection_assignments_plugin_collection_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_collection_assignments_plugin_collection_id ON public.plugin_collection_assignments USING btree (plugin_collection_id);


--
-- Name: idx_plugin_collection_assignments_server_group_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_collection_assignments_server_group_id ON public.plugin_collection_assignments USING btree (server_group_id);


--
-- Name: idx_plugin_collection_plugins_mc_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_collection_plugins_mc_network_id ON public.plugin_collection_plugins USING btree (mc_network_id);


--
-- Name: idx_plugin_collection_plugins_plugin_collection_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_collection_plugins_plugin_collection_id ON public.plugin_collection_plugins USING btree (plugin_collection_id);


--
-- Name: idx_plugin_collection_plugins_plugin_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_collection_plugins_plugin_id ON public.plugin_collection_plugins USING btree (plugin_id);


--
-- Name: idx_plugin_collections_mc_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugin_collections_mc_network_id ON public.plugin_collections USING btree (mc_network_id);


--
-- Name: idx_plugins_mc_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_plugins_mc_network_id ON public.plugins USING btree (mc_network_id);


--
-- Name: idx_server_groups_active; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_server_groups_active ON public.server_groups USING btree (active);


--
-- Name: idx_server_groups_blueprint_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_server_groups_blueprint_id ON public.server_groups USING btree (blueprint_id);


--
-- Name: idx_server_groups_mc_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_server_groups_mc_network_id ON public.server_groups USING btree (mc_network_id);


--
-- Name: idx_server_groups_name; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_server_groups_name ON public.server_groups USING btree (name);


--
-- Name: idx_server_groups_tags; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_server_groups_tags ON public.server_groups USING gin (tags);


--
-- Name: idx_server_groups_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_server_groups_type ON public.server_groups USING btree (type);


--
-- Name: idx_serverhosts_deactivated_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_serverhosts_deactivated_at ON public.serverhosts USING btree (deactivated_at);


--
-- Name: idx_serverhosts_host_name; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_serverhosts_host_name ON public.serverhosts USING btree (host_name);


--
-- Name: idx_serverhosts_mc_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_serverhosts_mc_network_id ON public.serverhosts USING btree (mc_network_id);


--
-- Name: idx_serverhosts_started_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_serverhosts_started_at ON public.serverhosts USING btree (started_at);


--
-- Name: idx_servers_active; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_servers_active ON public.servers USING btree (mc_network_id, server_group_id, numerical_id) WHERE (state <> 'STOPPED'::text);


--
-- Name: idx_servers_group_numerical_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_servers_group_numerical_unique ON public.servers USING btree (server_group_id, numerical_id) WHERE (server_group_id IS NOT NULL);


--
-- Name: idx_servers_mc_network_group; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_servers_mc_network_group ON public.servers USING btree (mc_network_id, server_group_id);


--
-- Name: idx_servers_mc_network_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_servers_mc_network_id ON public.servers USING btree (mc_network_id);


--
-- Name: idx_servers_mc_network_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_servers_mc_network_state ON public.servers USING btree (mc_network_id, state);


--
-- Name: idx_servers_persistent_server_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_servers_persistent_server_id ON public.servers USING btree (persistent_server_id);


--
-- Name: idx_servers_persistent_server_id_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_servers_persistent_server_id_unique ON public.servers USING btree (persistent_server_id) WHERE (persistent_server_id IS NOT NULL);


--
-- Name: idx_servers_server_group_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_servers_server_group_id ON public.servers USING btree (server_group_id);


--
-- Name: idx_servers_serverhost_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_servers_serverhost_id ON public.servers USING btree (serverhost_id);


--
-- Name: idx_servers_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_servers_state ON public.servers USING btree (state);


--
-- Name: invitation_email_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX invitation_email_idx ON public.invitation USING btree (email);


--
-- Name: invitation_organizationId_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "invitation_organizationId_idx" ON public.invitation USING btree ("organizationId");


--
-- Name: member_organizationId_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "member_organizationId_idx" ON public.member USING btree ("organizationId");


--
-- Name: member_userId_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "member_userId_idx" ON public.member USING btree ("userId");


--
-- Name: organizationRole_organizationId_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "organizationRole_organizationId_idx" ON public."organizationRole" USING btree ("organizationId");


--
-- Name: organizationRole_role_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "organizationRole_role_idx" ON public."organizationRole" USING btree (role);


--
-- Name: organization_slug_uidx; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX organization_slug_uidx ON public.organization USING btree (slug);


--
-- Name: passkey_credentialID_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "passkey_credentialID_idx" ON public.passkey USING btree ("credentialID");


--
-- Name: passkey_old_credentialID_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "passkey_old_credentialID_idx" ON public.passkey_old USING btree ("credentialID");


--
-- Name: passkey_old_userId_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "passkey_old_userId_idx" ON public.passkey_old USING btree ("userId");


--
-- Name: passkey_userId_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "passkey_userId_idx" ON public.passkey USING btree ("userId");


--
-- Name: persistent_servers_mc_network_id_lower_name_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX persistent_servers_mc_network_id_lower_name_key ON public.persistent_servers USING btree (mc_network_id, lower(name));


--
-- Name: server_groups_mc_network_id_lower_name_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX server_groups_mc_network_id_lower_name_key ON public.server_groups USING btree (mc_network_id, lower(name));


--
-- Name: persistent_servers persistent_servers_network_state_change; Type: TRIGGER; Schema: public; Owner: -
--

CREATE CONSTRAINT TRIGGER persistent_servers_network_state_change AFTER INSERT OR DELETE OR UPDATE ON public.persistent_servers DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.record_network_state_change('persistent_server');


--
-- Name: server_groups server_groups_network_state_change; Type: TRIGGER; Schema: public; Owner: -
--

CREATE CONSTRAINT TRIGGER server_groups_network_state_change AFTER INSERT OR DELETE OR UPDATE ON public.server_groups DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.record_network_state_change('server_group');


--
-- Name: servers servers_network_state_change; Type: TRIGGER; Schema: public; Owner: -
--

CREATE CONSTRAINT TRIGGER servers_network_state_change AFTER INSERT OR DELETE OR UPDATE ON public.servers DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.record_network_state_change('server');


--
-- Name: session_userId_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "session_userId_idx" ON public.session USING btree ("userId");


--
-- Name: userIpAddress_userId_ipAddress_uidx; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX "userIpAddress_userId_ipAddress_uidx" ON public."userIpAddress" USING btree ("userId", "ipAddress");


--
-- Name: userIpAddress_userId_lastSeenAt_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX "userIpAddress_userId_lastSeenAt_idx" ON public."userIpAddress" USING btree ("userId", "lastSeenAt" DESC);


--
-- Name: verification_identifier_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX verification_identifier_idx ON public.verification USING btree (identifier);


--
-- Name: account account_userId_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account
    ADD CONSTRAINT "account_userId_fkey" FOREIGN KEY ("userId") REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: blueprints blueprints_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.blueprints
    ADD CONSTRAINT blueprints_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id);


--
-- Name: manual_server_starts fk_manual_server_starts_group_network; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.manual_server_starts
    ADD CONSTRAINT fk_manual_server_starts_group_network FOREIGN KEY (server_group_id, mc_network_id) REFERENCES public.server_groups(id, mc_network_id) ON DELETE CASCADE;


--
-- Name: manual_server_starts fk_manual_server_starts_network; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.manual_server_starts
    ADD CONSTRAINT fk_manual_server_starts_network FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: network_encryption_keys fk_network_encryption_keys_network; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_encryption_keys
    ADD CONSTRAINT fk_network_encryption_keys_network FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: network_environment_variables fk_network_environment_variables_network; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_environment_variables
    ADD CONSTRAINT fk_network_environment_variables_network FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: network_secrets fk_network_secrets_network; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_secrets
    ADD CONSTRAINT fk_network_secrets_network FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: invitation invitation_inviterId_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.invitation
    ADD CONSTRAINT "invitation_inviterId_fkey" FOREIGN KEY ("inviterId") REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: invitation invitation_organizationId_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.invitation
    ADD CONSTRAINT "invitation_organizationId_fkey" FOREIGN KEY ("organizationId") REFERENCES public.organization(id) ON DELETE CASCADE;


--
-- Name: mc_network_passwords mc_network_passwords_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mc_network_passwords
    ADD CONSTRAINT mc_network_passwords_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: mc_networks mc_networks_assigned_controller_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mc_networks
    ADD CONSTRAINT mc_networks_assigned_controller_id_fkey FOREIGN KEY (assigned_controller_id) REFERENCES public.controllers(id);


--
-- Name: member member_organizationId_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.member
    ADD CONSTRAINT "member_organizationId_fkey" FOREIGN KEY ("organizationId") REFERENCES public.organization(id) ON DELETE CASCADE;


--
-- Name: member member_userId_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.member
    ADD CONSTRAINT "member_userId_fkey" FOREIGN KEY ("userId") REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: network_players network_players_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_players
    ADD CONSTRAINT network_players_network_id_fkey FOREIGN KEY (network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: network_players network_players_player_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_players
    ADD CONSTRAINT network_players_player_id_fkey FOREIGN KEY (player_id) REFERENCES public.global_players(id) ON DELETE CASCADE;


--
-- Name: network_state_changes network_state_changes_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_state_changes
    ADD CONSTRAINT network_state_changes_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: network_state_relayed_revisions network_state_relayed_revisions_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_state_relayed_revisions
    ADD CONSTRAINT network_state_relayed_revisions_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: network_state_revisions network_state_revisions_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.network_state_revisions
    ADD CONSTRAINT network_state_revisions_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: organizationRole organizationRole_organizationId_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public."organizationRole"
    ADD CONSTRAINT "organizationRole_organizationId_fkey" FOREIGN KEY ("organizationId") REFERENCES public.organization(id) ON DELETE CASCADE;


--
-- Name: passkey passkey_userId_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.passkey
    ADD CONSTRAINT "passkey_userId_fkey" FOREIGN KEY ("userId") REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: persistent_servers persistent_servers_blueprint_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.persistent_servers
    ADD CONSTRAINT persistent_servers_blueprint_id_fkey FOREIGN KEY (blueprint_id, mc_network_id) REFERENCES public.blueprints(id, mc_network_id);


--
-- Name: persistent_servers persistent_servers_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.persistent_servers
    ADD CONSTRAINT persistent_servers_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id);


--
-- Name: persistent_servers persistent_servers_serverhost_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.persistent_servers
    ADD CONSTRAINT persistent_servers_serverhost_id_fkey FOREIGN KEY (serverhost_id, mc_network_id) REFERENCES public.serverhosts(id, mc_network_id);


--
-- Name: player_client_settings player_client_settings_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.player_client_settings
    ADD CONSTRAINT player_client_settings_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.player_sessions(id) ON DELETE CASCADE;


--
-- Name: player_profiles player_profiles_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE public.player_profiles
    ADD CONSTRAINT player_profiles_network_id_fkey FOREIGN KEY (network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE NOT VALID;


--
-- Name: player_profiles player_profiles_player_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.player_profiles
    ADD CONSTRAINT player_profiles_player_id_fkey FOREIGN KEY (player_id) REFERENCES public.global_players(id) ON DELETE CASCADE;


--
-- Name: player_sessions player_sessions_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.player_sessions
    ADD CONSTRAINT player_sessions_network_id_fkey FOREIGN KEY (network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: player_sessions player_sessions_player_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.player_sessions
    ADD CONSTRAINT player_sessions_player_id_fkey FOREIGN KEY (player_id) REFERENCES public.global_players(id) ON DELETE CASCADE;


--
-- Name: plugin_assignments plugin_assignments_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_assignments
    ADD CONSTRAINT plugin_assignments_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: plugin_assignments plugin_assignments_persistent_server_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_assignments
    ADD CONSTRAINT plugin_assignments_persistent_server_id_fkey FOREIGN KEY (persistent_server_id, mc_network_id) REFERENCES public.persistent_servers(id, mc_network_id) ON DELETE CASCADE;


--
-- Name: plugin_assignments plugin_assignments_plugin_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_assignments
    ADD CONSTRAINT plugin_assignments_plugin_id_fkey FOREIGN KEY (plugin_id, mc_network_id) REFERENCES public.plugins(id, mc_network_id) ON DELETE CASCADE;


--
-- Name: plugin_assignments plugin_assignments_server_group_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_assignments
    ADD CONSTRAINT plugin_assignments_server_group_id_fkey FOREIGN KEY (server_group_id, mc_network_id) REFERENCES public.server_groups(id, mc_network_id) ON DELETE CASCADE;


--
-- Name: plugin_collection_assignments plugin_collection_assignments_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_assignments
    ADD CONSTRAINT plugin_collection_assignments_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: plugin_collection_assignments plugin_collection_assignments_persistent_server_id_mc_netw_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_assignments
    ADD CONSTRAINT plugin_collection_assignments_persistent_server_id_mc_netw_fkey FOREIGN KEY (persistent_server_id, mc_network_id) REFERENCES public.persistent_servers(id, mc_network_id) ON DELETE CASCADE;


--
-- Name: plugin_collection_assignments plugin_collection_assignments_plugin_collection_id_mc_netw_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_assignments
    ADD CONSTRAINT plugin_collection_assignments_plugin_collection_id_mc_netw_fkey FOREIGN KEY (plugin_collection_id, mc_network_id) REFERENCES public.plugin_collections(id, mc_network_id) ON DELETE CASCADE;


--
-- Name: plugin_collection_assignments plugin_collection_assignments_server_group_id_mc_network_i_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_assignments
    ADD CONSTRAINT plugin_collection_assignments_server_group_id_mc_network_i_fkey FOREIGN KEY (server_group_id, mc_network_id) REFERENCES public.server_groups(id, mc_network_id) ON DELETE CASCADE;


--
-- Name: plugin_collection_plugins plugin_collection_plugins_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_plugins
    ADD CONSTRAINT plugin_collection_plugins_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: plugin_collection_plugins plugin_collection_plugins_plugin_collection_id_mc_network__fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_plugins
    ADD CONSTRAINT plugin_collection_plugins_plugin_collection_id_mc_network__fkey FOREIGN KEY (plugin_collection_id, mc_network_id) REFERENCES public.plugin_collections(id, mc_network_id) ON DELETE CASCADE;


--
-- Name: plugin_collection_plugins plugin_collection_plugins_plugin_id_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collection_plugins
    ADD CONSTRAINT plugin_collection_plugins_plugin_id_mc_network_id_fkey FOREIGN KEY (plugin_id, mc_network_id) REFERENCES public.plugins(id, mc_network_id) ON DELETE CASCADE;


--
-- Name: plugin_collections plugin_collections_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugin_collections
    ADD CONSTRAINT plugin_collections_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: plugins plugins_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plugins
    ADD CONSTRAINT plugins_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: rolling_restarts rolling_restarts_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rolling_restarts
    ADD CONSTRAINT rolling_restarts_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id) ON DELETE CASCADE;


--
-- Name: rolling_restarts rolling_restarts_server_group_id_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rolling_restarts
    ADD CONSTRAINT rolling_restarts_server_group_id_mc_network_id_fkey FOREIGN KEY (server_group_id, mc_network_id) REFERENCES public.server_groups(id, mc_network_id) ON DELETE CASCADE;


--
-- Name: server_groups server_groups_blueprint_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.server_groups
    ADD CONSTRAINT server_groups_blueprint_id_fkey FOREIGN KEY (blueprint_id, mc_network_id) REFERENCES public.blueprints(id, mc_network_id);


--
-- Name: server_groups server_groups_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.server_groups
    ADD CONSTRAINT server_groups_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id);


--
-- Name: serverhosts serverhosts_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.serverhosts
    ADD CONSTRAINT serverhosts_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id);


--
-- Name: servers servers_mc_network_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.servers
    ADD CONSTRAINT servers_mc_network_id_fkey FOREIGN KEY (mc_network_id) REFERENCES public.mc_networks(id);


--
-- Name: servers servers_persistent_server_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.servers
    ADD CONSTRAINT servers_persistent_server_id_fkey FOREIGN KEY (persistent_server_id, mc_network_id) REFERENCES public.persistent_servers(id, mc_network_id);


--
-- Name: servers servers_server_group_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.servers
    ADD CONSTRAINT servers_server_group_id_fkey FOREIGN KEY (server_group_id, mc_network_id) REFERENCES public.server_groups(id, mc_network_id);


--
-- Name: servers servers_serverhost_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.servers
    ADD CONSTRAINT servers_serverhost_id_fkey FOREIGN KEY (serverhost_id, mc_network_id) REFERENCES public.serverhosts(id, mc_network_id);


--
-- Name: session session_userId_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.session
    ADD CONSTRAINT "session_userId_fkey" FOREIGN KEY ("userId") REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- Name: userIpAddress userIpAddress_userId_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public."userIpAddress"
    ADD CONSTRAINT "userIpAddress_userId_fkey" FOREIGN KEY ("userId") REFERENCES public."user"(id) ON DELETE CASCADE;


--
-- PostgreSQL database dump complete
--

\unrestrict TvFvbzRrrgvM4AhKOkgliH5EFLT4lsfwthH45XLfNvEidJIwmXrLd0hb2putZcs


--
-- Dbmate schema migrations
--

INSERT INTO public.schema_migrations (version) VALUES
    ('20250621194755'),
    ('20251113093431'),
    ('20251213185924'),
    ('20251213193244'),
    ('20251214123905'),
    ('20251218100613'),
    ('20260106000000'),
    ('20260114000000'),
    ('20260122000000'),
    ('20260208000000'),
    ('20260214153000'),
    ('20260214205000'),
    ('20260215111127'),
    ('20260221120000'),
    ('20260321120000'),
    ('20260417120000'),
    ('20260511140235'),
    ('20260511153033'),
    ('20260527120000'),
    ('20260715120000'),
    ('20260719160000'),
    ('20260726120000'),
    ('20260811120000'),
    ('20260818120000'),
    ('20260819130000'),
    ('20260904120000'),
    ('20261009120000'),
    ('20261027120000'),
    ('20261027120100'),
    ('20261105120000'),
    ('20261108200000'),
    ('20261212120000'),
    ('20261224120000'),
    ('20261225120000'),
    ('20261225120100');
