CREATE EXTENSION IF NOT EXISTS timescaledb;
CREATE EXTENSION IF NOT EXISTS btree_gist;
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE FUNCTION reject_row_mutation() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = TG_ARGV[0];
END;
$$;

-- Panel state and credentials
CREATE TABLE platform_state (
    singleton BIGINT PRIMARY KEY CHECK (singleton = 1),
    mode TEXT NOT NULL CHECK (mode IN ('starting', 'ready', 'maintenance', 'reconciling', 'update_incomplete')),
    instance_id TEXT NOT NULL CHECK (instance_id <> ''),
    controller_epoch BIGINT NOT NULL CHECK (controller_epoch > 0),
    restore_epoch BIGINT NOT NULL DEFAULT 0 CHECK (restore_epoch >= 0),
    takeover_required BOOLEAN NOT NULL DEFAULT FALSE,
    credential_key_version BIGINT NOT NULL CHECK (credential_key_version > 0),
    release_version TEXT NOT NULL DEFAULT '',
    release_digest TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE system_settings (
    key TEXT PRIMARY KEY CHECK (key IN (
        'operation_retention_days', 'usage_raw_retention_days', 'usage_cycle_retention_days',
        'notification_retention_days', 'emergency_dual_control', 'ksm_enabled',
        'traffic_policy_defaults', 'virtualization_defaults', 'remote_vnc_enabled', 'accent_rgb',
        'site_name', 'site_logo', 'site_favicon', 'panel_timezone'
    )),
    value_json JSONB NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    updated_at TIMESTAMPTZ NOT NULL,
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    CHECK (key <> 'ksm_enabled' OR jsonb_typeof(value_json) = 'boolean'),
    CONSTRAINT system_settings_usage_retention_window CHECK (key <> 'usage_raw_retention_days' OR
        (jsonb_typeof(value_json) = 'number' AND value_json BETWEEN '35'::jsonb AND '365'::jsonb)),
    CHECK (key <> 'remote_vnc_enabled' OR jsonb_typeof(value_json) = 'boolean')
);

CREATE TABLE credential_key_rotations (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    from_version BIGINT NOT NULL CHECK (from_version > 0),
    target_version BIGINT NOT NULL UNIQUE CHECK (target_version > from_version),
    phase TEXT NOT NULL CHECK (phase IN ('staged', 'database_reencrypted', 'activated')),
    outcome TEXT NOT NULL CHECK (outcome IN ('pending', 'completed')),
    previous_mode TEXT NOT NULL CHECK (previous_mode = 'ready'),
    request_id TEXT NOT NULL CHECK (request_id <> ''),
    actor_kind TEXT NOT NULL CHECK (actor_kind IN ('user', 'api_token')),
    actor_id TEXT NOT NULL CHECK (actor_id <> ''),
    actor_role TEXT NOT NULL CHECK (actor_role IN ('administrator', 'operator')),
    idempotency_key TEXT NOT NULL CHECK (idempotency_key <> ''),
    started_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ,
    CHECK ((outcome = 'completed') = (phase = 'activated' AND finished_at IS NOT NULL)),
    UNIQUE (actor_kind, actor_id, idempotency_key)
);

CREATE UNIQUE INDEX idx_credential_key_rotation_pending
    ON credential_key_rotations((1))
    WHERE outcome = 'pending';

-- Providers, hosts and control identities
CREATE TABLE providers (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    kind TEXT NOT NULL CHECK (kind IN ('pve', 'native_qemu')),
    profile TEXT NOT NULL,
    name TEXT NOT NULL UNIQUE CHECK (name <> ''),
    state TEXT NOT NULL CHECK (state IN ('active', 'disabled', 'draining', 'removed', 'conflict')),
    capabilities TEXT[] NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    last_synced_at TIMESTAMPTZ,
    CONSTRAINT ck_providers_profile CHECK (
        (kind = 'pve' AND profile = 'pve')
        OR (kind = 'native_qemu' AND profile IN ('native_qemu', 'virtfusion'))
    )
);

CREATE TRIGGER providers_state_transition
BEFORE UPDATE OF state ON providers
FOR EACH ROW
WHEN (
    OLD.state = 'removed'
    OR (OLD.state = 'active' AND NEW.state NOT IN ('active', 'disabled', 'draining', 'conflict'))
    OR (OLD.state = 'disabled' AND NEW.state NOT IN ('active', 'disabled', 'draining', 'removed', 'conflict'))
    OR (OLD.state = 'draining' AND NEW.state NOT IN ('disabled', 'draining', 'removed', 'conflict'))
    OR (OLD.state = 'conflict' AND NEW.state NOT IN ('disabled', 'draining', 'conflict'))
)
EXECUTE FUNCTION reject_row_mutation('invalid provider state transition');

CREATE TRIGGER providers_removed_immutable
BEFORE UPDATE ON providers
FOR EACH ROW
WHEN (OLD.state = 'removed')
EXECUTE FUNCTION reject_row_mutation('removed provider is immutable');

CREATE SEQUENCE availability_zone_numbers MAXVALUE 9007199254740991;

CREATE TABLE availability_zones (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    number BIGINT NOT NULL DEFAULT nextval('availability_zone_numbers')
        CONSTRAINT availability_zones_number_unique UNIQUE
        CONSTRAINT availability_zones_number_positive CHECK (number BETWEEN 1 AND 9007199254740991),
    name TEXT NOT NULL UNIQUE CHECK (name <> '' AND length(name) <= 128),
    default_zone BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);
ALTER SEQUENCE availability_zone_numbers OWNED BY availability_zones.number;

CREATE UNIQUE INDEX idx_availability_zones_default
    ON availability_zones((1))
    WHERE default_zone = TRUE;

CREATE TABLE hosts (
    id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY CHECK (id > 0),
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    availability_zone_id TEXT NOT NULL DEFAULT 'availability_zone_default'
        REFERENCES availability_zones(id) ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK (name <> ''),
    guest_timezone TEXT NOT NULL DEFAULT 'UTC',
    ssh_address TEXT NOT NULL,
    ssh_port BIGINT NOT NULL,
    data_plane_address TEXT NOT NULL DEFAULT '',
    ssh_host_key TEXT NOT NULL DEFAULT '',
    host_key_fingerprint TEXT NOT NULL DEFAULT '',
    host_key_state TEXT NOT NULL DEFAULT 'unprobed'
        CHECK (host_key_state IN ('unprobed', 'pending_confirmation', 'confirmed', 'change_pending')),
    pending_ssh_host_key TEXT NOT NULL DEFAULT '',
    pending_host_key_fingerprint TEXT NOT NULL DEFAULT '',
    pending_ssh_address TEXT NOT NULL DEFAULT '',
    pending_ssh_port BIGINT CHECK (pending_ssh_port IS NULL OR pending_ssh_port BETWEEN 1 AND 65535),
    installation_id TEXT NOT NULL DEFAULT '',
    native_machine_id TEXT NOT NULL DEFAULT '',
    pve_cluster_identity TEXT NOT NULL DEFAULT '',
    pve_node_name TEXT NOT NULL DEFAULT '',
    operating_system TEXT NOT NULL DEFAULT '' CHECK (operating_system IN ('', 'linux')),
    architecture TEXT NOT NULL DEFAULT '' CHECK (architecture IN ('', 'amd64', 'arm64')),
    profile TEXT NOT NULL CHECK (profile IN ('pve', 'native_qemu')),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('pending', 'enrolled', 'removed')),
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    maintenance BOOLEAN NOT NULL,
    ksm_enabled BOOLEAN NOT NULL DEFAULT TRUE,
    ksm_override BOOLEAN,
    ksm_revision BIGINT NOT NULL DEFAULT 1 CHECK (ksm_revision > 0),
    ksm_source_revision BIGINT NOT NULL DEFAULT 1 CHECK (ksm_source_revision > 0),
    vcpu_limit BIGINT NOT NULL DEFAULT 0 CHECK (vcpu_limit >= 0),
    memory_limit_bytes BIGINT NOT NULL DEFAULT 0 CHECK (memory_limit_bytes >= 0),
    storage_limit_bytes BIGINT NOT NULL DEFAULT 0 CHECK (storage_limit_bytes >= 0),
    capacity_policy_revision BIGINT NOT NULL DEFAULT 1 CHECK (capacity_policy_revision > 0),
    virtualization_defaults_json JSONB NOT NULL DEFAULT '{
        "schema_version": 2,
        "qemu": {
            "cpu_type": "portable-v2-aes",
            "machine_family": "q35",
            "on_boot": true,
            "guest_agent": true,
            "balloon": true,
            "system_disk": {
                "bus": "scsi",
                "cache": "none",
                "io": "io_uring",
                "discard": true,
                "ssd": true,
                "io_thread": true
            },
            "network_queues": 0
        },
        "lxc": {"on_boot": true}
    }',
    virtualization_overrides_json JSONB NOT NULL DEFAULT
        '{"schema_version": 1, "qemu": {"system_disk": {}}, "lxc": {}}',
    virtualization_defaults_revision BIGINT NOT NULL DEFAULT 1 CHECK (virtualization_defaults_revision > 0),
    virtualization_defaults_source_revision BIGINT NOT NULL DEFAULT 1
        CHECK (virtualization_defaults_source_revision > 0),
    traffic_policy_json JSONB NOT NULL DEFAULT '{
        "direction": "egress",
        "warning_thresholds_basis_points": [8000, 9500],
        "enforcement": "rate_limit",
        "enforcement_rate_kbps": 100
    }',
    traffic_policy_overrides_json JSONB NOT NULL DEFAULT '{"schema_version": 1}',
    traffic_policy_revision BIGINT NOT NULL DEFAULT 1 CHECK (traffic_policy_revision > 0),
    traffic_policy_source_revision BIGINT NOT NULL DEFAULT 1 CHECK (traffic_policy_source_revision > 0),
    version TEXT NOT NULL DEFAULT '',
    release_digest TEXT NOT NULL DEFAULT '',
    capabilities TEXT[] NOT NULL DEFAULT '{}',
    object_drivers TEXT[] NOT NULL DEFAULT '{}' CHECK (cardinality(object_drivers) <= 5),
    pbs_supported BOOLEAN NOT NULL DEFAULT FALSE,
    address_verified_at TIMESTAMPTZ,
    last_seen_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (provider_id, name),
    UNIQUE (id, provider_id),
    CHECK (profile = 'native_qemu' OR native_machine_id = ''),
    CHECK (profile = 'pve' OR (pve_cluster_identity = '' AND pve_node_name = '')),
    CHECK ((pve_cluster_identity = '') = (pve_node_name = '')),
    CHECK (lifecycle <> 'enrolled' OR native_machine_id <> '' OR pve_cluster_identity <> ''),
    CHECK (ksm_override IS NULL OR ksm_enabled = ksm_override),
    CHECK (
        (ssh_address = '' AND ssh_port = 0)
        OR (ssh_address <> '' AND ssh_port BETWEEN 1 AND 65535)
    ),
    CHECK (
        lifecycle <> 'enrolled'
        OR (
            installation_id <> '' AND (
                (ssh_address <> '' AND ssh_host_key <> '' AND host_key_fingerprint <> ''
                    AND host_key_state IN ('confirmed', 'change_pending'))
                OR (ssh_host_key = '' AND host_key_fingerprint = ''
                    AND host_key_state = 'unprobed')
            )
        )
    ),
    CHECK (lifecycle = 'enrolled' OR maintenance = FALSE),
    CHECK (lifecycle <> 'removed' OR enabled = FALSE),
    CHECK ((host_key_state IN ('pending_confirmation', 'change_pending')) =
        (pending_ssh_host_key <> '' AND pending_host_key_fingerprint <> '')),
    CHECK ((pending_ssh_address = '') = (pending_ssh_port IS NULL)),
    CHECK (host_key_state <> 'confirmed' OR (pending_ssh_host_key = '' AND pending_host_key_fingerprint = '')),
    CHECK ((installation_id = '') = (release_digest = '')),
    CHECK ((installation_id = '') = (operating_system = '' AND architecture = ''))
);

CREATE UNIQUE INDEX idx_hosts_active_name
    ON hosts(name)
    WHERE lifecycle <> 'removed';

CREATE UNIQUE INDEX idx_hosts_active_pve_source
    ON hosts(provider_id)
    WHERE profile = 'pve' AND lifecycle <> 'removed';

CREATE UNIQUE INDEX idx_hosts_installation_id
    ON hosts(installation_id)
    WHERE installation_id <> '';

CREATE UNIQUE INDEX idx_hosts_active_native_machine
    ON hosts(native_machine_id)
    WHERE lifecycle <> 'removed' AND native_machine_id <> '';

CREATE UNIQUE INDEX idx_hosts_active_pve_node
    ON hosts(pve_cluster_identity, pve_node_name)
    WHERE lifecycle <> 'removed' AND pve_cluster_identity <> '';

CREATE UNIQUE INDEX idx_hosts_id_installation
    ON hosts(id, installation_id);

CREATE INDEX idx_hosts_availability_zone
    ON hosts(availability_zone_id, id)
    WHERE lifecycle <> 'removed';

CREATE INDEX idx_hosts_placement
    ON hosts(provider_id, availability_zone_id, id)
    WHERE lifecycle = 'enrolled' AND enabled = TRUE AND maintenance = FALSE;

CREATE TRIGGER hosts_lifecycle_transition
BEFORE UPDATE OF lifecycle ON hosts
FOR EACH ROW
WHEN (
    OLD.lifecycle = 'removed'
    OR (OLD.lifecycle = 'pending' AND NEW.lifecycle NOT IN ('pending', 'enrolled', 'removed'))
    OR (OLD.lifecycle = 'enrolled' AND NEW.lifecycle NOT IN ('enrolled', 'removed'))
)
EXECUTE FUNCTION reject_row_mutation('invalid host lifecycle transition');

CREATE TRIGGER hosts_removed_immutable
BEFORE UPDATE ON hosts
FOR EACH ROW
WHEN (OLD.lifecycle = 'removed')
EXECUTE FUNCTION reject_row_mutation('removed host is immutable');

CREATE TRIGGER hosts_identity_immutable
BEFORE UPDATE ON hosts
FOR EACH ROW
WHEN (
    OLD.id <> NEW.id OR OLD.provider_id <> NEW.provider_id
    OR (OLD.profile <> NEW.profile AND NOT (
        OLD.lifecycle = 'pending' AND NEW.lifecycle = 'pending'
        AND OLD.installation_id = '' AND NEW.installation_id = ''
        AND OLD.native_machine_id = '' AND NEW.native_machine_id = ''
        AND OLD.pve_cluster_identity = '' AND NEW.pve_cluster_identity = ''
        AND NEW.host_key_state = 'unprobed' AND NEW.ssh_host_key = ''
        AND NEW.host_key_fingerprint = '' AND NEW.pending_ssh_host_key = ''
        AND NEW.pending_host_key_fingerprint = ''
    ))
    OR (OLD.native_machine_id <> '' AND OLD.native_machine_id <> NEW.native_machine_id)
    OR (OLD.pve_cluster_identity <> '' AND
        (OLD.pve_cluster_identity <> NEW.pve_cluster_identity OR OLD.pve_node_name <> NEW.pve_node_name))
)
EXECUTE FUNCTION reject_row_mutation('Host identity is immutable');

CREATE TABLE restore_takeover_hosts (
    restore_epoch BIGINT NOT NULL CHECK (restore_epoch > 0),
    host_id BIGINT NOT NULL REFERENCES hosts(id),
    previous_identity_id TEXT NOT NULL CHECK (previous_identity_id <> ''),
    completed_identity_id TEXT,
    completed_at TIMESTAMPTZ,
    PRIMARY KEY (restore_epoch, host_id),
    CHECK ((completed_identity_id IS NULL) = (completed_at IS NULL))
);

CREATE TABLE host_traffic_policy_revisions (
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    revision BIGINT NOT NULL CHECK (revision > 0),
    policy_json JSONB NOT NULL,
    effective_at TIMESTAMPTZ NOT NULL,
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    PRIMARY KEY (host_id, revision)
);

CREATE INDEX idx_host_traffic_policy_revisions_effective
    ON host_traffic_policy_revisions(host_id, effective_at DESC, revision DESC);

CREATE TRIGGER host_traffic_policy_revisions_immutable
BEFORE UPDATE OR DELETE ON host_traffic_policy_revisions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Host traffic policy revision is immutable');

CREATE TABLE host_capacities (
    host_id BIGINT PRIMARY KEY,
    installation_id TEXT NOT NULL CHECK (installation_id <> ''),
    boot_id TEXT NOT NULL CHECK (boot_id <> ''),
    physical_vcpus BIGINT NOT NULL CHECK (physical_vcpus > 0),
    physical_memory_bytes BIGINT NOT NULL CHECK (physical_memory_bytes >= 0),
    zfs_arc_size_bytes BIGINT,
    zfs_arc_max_bytes BIGINT,
    source_revision TEXT NOT NULL CHECK (source_revision <> ''),
    observed_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT ck_host_capacities_zfs_arc CHECK (
        (zfs_arc_size_bytes IS NULL AND zfs_arc_max_bytes IS NULL)
        OR (zfs_arc_size_bytes >= 0 AND zfs_arc_max_bytes > 0)
    ),
    FOREIGN KEY (host_id, installation_id) REFERENCES hosts(id, installation_id) ON DELETE RESTRICT
);

CREATE TABLE host_health (
    host_id BIGINT PRIMARY KEY,
    installation_id TEXT NOT NULL CHECK (installation_id <> ''),
    control_state TEXT NOT NULL
        CHECK (control_state IN ('unknown', 'ready', 'unreachable', 'mismatch', 'failed', 'backlogged', 'unsynchronized')),
    daemon_state TEXT NOT NULL
        CHECK (daemon_state IN ('unknown', 'ready', 'unreachable', 'mismatch', 'failed', 'backlogged', 'unsynchronized')),
    driver_state TEXT NOT NULL
        CHECK (driver_state IN ('unknown', 'ready', 'unreachable', 'mismatch', 'failed', 'backlogged', 'unsynchronized')),
    meter_state TEXT NOT NULL
        CHECK (meter_state IN ('unknown', 'ready', 'unreachable', 'mismatch', 'failed', 'backlogged', 'unsynchronized')),
    clock_state TEXT NOT NULL
        CHECK (clock_state IN ('unknown', 'ready', 'unreachable', 'mismatch', 'failed', 'backlogged', 'unsynchronized')),
    problem_code TEXT NOT NULL DEFAULT '' CHECK (length(problem_code) <= 128),
    clock_offset_millis BIGINT NOT NULL DEFAULT 0,
    free_state_bytes BIGINT NOT NULL CHECK (free_state_bytes >= 0),
    meter_backlog_bytes BIGINT NOT NULL CHECK (meter_backlog_bytes >= 0),
    load_average_1m DOUBLE PRECISION CHECK (load_average_1m IS NULL OR load_average_1m >= 0),
    load_average_5m DOUBLE PRECISION CHECK (load_average_5m IS NULL OR load_average_5m >= 0),
    load_average_15m DOUBLE PRECISION CHECK (load_average_15m IS NULL OR load_average_15m >= 0),
    CHECK (
        (load_average_1m IS NULL AND load_average_5m IS NULL AND load_average_15m IS NULL)
        OR (load_average_1m IS NOT NULL AND load_average_5m IS NOT NULL AND load_average_15m IS NOT NULL)
    ),
    ksm_supported BOOLEAN NOT NULL DEFAULT FALSE,
    ksm_enabled BOOLEAN NOT NULL DEFAULT FALSE,
    ksm_running BOOLEAN NOT NULL DEFAULT FALSE,
    ksm_problem_code TEXT NOT NULL DEFAULT '' CHECK (length(ksm_problem_code) <= 128),
    applied_host_state_json JSONB NOT NULL DEFAULT 'null'
        CHECK (jsonb_typeof(applied_host_state_json) IN ('null', 'object')),
    checked_at TIMESTAMPTZ NOT NULL,
    FOREIGN KEY (host_id, installation_id) REFERENCES hosts(id, installation_id) ON DELETE RESTRICT
);

CREATE TABLE host_identities (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    public_key TEXT NOT NULL UNIQUE CHECK (public_key <> ''),
    private_key_ciphertext BYTEA NOT NULL CHECK (
        (state <> 'revoked' AND octet_length(private_key_ciphertext) > 0)
        OR (state = 'revoked' AND octet_length(private_key_ciphertext) = 0)
    ),
    cipher_version BIGINT NOT NULL CHECK (cipher_version > 0),
    generation BIGINT NOT NULL CHECK (generation > 0),
    key_version BIGINT NOT NULL CHECK (key_version > 0),
    state TEXT NOT NULL CHECK (state IN ('pending', 'active', 'retiring', 'revoked')),
    created_at TIMESTAMPTZ NOT NULL,
    activated_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    UNIQUE (host_id, generation),
    CHECK ((state = 'active') = (activated_at IS NOT NULL AND revoked_at IS NULL) OR state IN ('retiring', 'revoked')),
    CHECK (state <> 'revoked' OR revoked_at IS NOT NULL)
);

CREATE UNIQUE INDEX idx_host_identities_active
    ON host_identities(host_id)
    WHERE state = 'active';

CREATE UNIQUE INDEX idx_host_identities_pending
    ON host_identities(host_id)
    WHERE state = 'pending';

CREATE UNIQUE INDEX idx_host_identities_retiring
    ON host_identities(host_id)
    WHERE state = 'retiring';

CREATE FUNCTION enforce_host_identities_transition() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT (
        OLD.id = NEW.id
        AND OLD.host_id = NEW.host_id
        AND OLD.public_key = NEW.public_key
        AND OLD.generation = NEW.generation
        AND OLD.state = NEW.state
        AND OLD.created_at = NEW.created_at
        AND OLD.activated_at IS NOT DISTINCT FROM NEW.activated_at
        AND OLD.revoked_at IS NOT DISTINCT FROM NEW.revoked_at
        AND OLD.state <> 'revoked'
        AND EXISTS (
            SELECT 1 FROM credential_key_rotations rotation
            WHERE rotation.outcome = 'pending' AND rotation.phase = 'staged'
              AND rotation.target_version = NEW.key_version
        )
    )
    AND (OLD.id <> NEW.id
        OR OLD.host_id <> NEW.host_id
        OR OLD.public_key <> NEW.public_key
        OR (NEW.state <> 'revoked' AND OLD.private_key_ciphertext <> NEW.private_key_ciphertext)
        OR OLD.cipher_version <> NEW.cipher_version
        OR OLD.generation <> NEW.generation
        OR OLD.key_version <> NEW.key_version
        OR OLD.created_at <> NEW.created_at
        OR OLD.state = 'revoked'
        OR (OLD.state = 'pending' AND NEW.state NOT IN ('active', 'revoked'))
        OR (OLD.state = 'active' AND NEW.state NOT IN ('retiring', 'revoked'))
        OR (OLD.state = 'retiring' AND NEW.state NOT IN ('active', 'revoked'))) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'invalid host identity transition';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER host_identities_transition
BEFORE UPDATE ON host_identities
FOR EACH ROW EXECUTE FUNCTION enforce_host_identities_transition();

CREATE TABLE host_control_identities (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    certificate_fingerprint TEXT NOT NULL UNIQUE CHECK (
        length(certificate_fingerprint) = 71
        AND substr(certificate_fingerprint, 1, 7) = 'sha256:'
        AND substr(certificate_fingerprint, 8) ~ '^[0-9a-f]+$'
    ),
    key_fingerprint TEXT NOT NULL CHECK (
        length(key_fingerprint) = 71
        AND substr(key_fingerprint, 1, 7) = 'sha256:'
        AND substr(key_fingerprint, 8) ~ '^[0-9a-f]+$'
    ),
    certificate_serial TEXT NOT NULL CHECK (certificate_serial <> ''),
    certificate_pem BYTEA NOT NULL CHECK (octet_length(certificate_pem) BETWEEN 1 AND 16384),
    state TEXT NOT NULL CHECK (state IN ('pending', 'active', 'revoked')),
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    activated_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ,
    UNIQUE (host_id, certificate_serial),
    CHECK ((state = 'pending') = (activated_at IS NULL AND revoked_at IS NULL)),
    CHECK ((state = 'active') = (activated_at IS NOT NULL AND revoked_at IS NULL)),
    CHECK ((state = 'revoked') = (revoked_at IS NOT NULL))
);

CREATE UNIQUE INDEX idx_host_control_identities_pending
    ON host_control_identities(host_id)
    WHERE state = 'pending';

CREATE UNIQUE INDEX idx_host_control_identities_active
    ON host_control_identities(host_id)
    WHERE state = 'active';

CREATE TRIGGER host_control_identities_immutable
BEFORE UPDATE ON host_control_identities
FOR EACH ROW
WHEN (
    OLD.id <> NEW.id
    OR OLD.host_id <> NEW.host_id
    OR OLD.certificate_fingerprint <> NEW.certificate_fingerprint
    OR OLD.key_fingerprint <> NEW.key_fingerprint
    OR OLD.certificate_serial <> NEW.certificate_serial
    OR OLD.certificate_pem <> NEW.certificate_pem
    OR OLD.expires_at <> NEW.expires_at
    OR OLD.created_at <> NEW.created_at
    OR OLD.state = 'revoked'
    OR (OLD.state = 'pending' AND NEW.state NOT IN ('active', 'revoked'))
    OR (OLD.state = 'active' AND NEW.state <> 'revoked')
)
EXECUTE FUNCTION reject_row_mutation('invalid host control identity transition');

CREATE TABLE controller_leases (
    host_id BIGINT PRIMARY KEY REFERENCES hosts(id) ON DELETE RESTRICT,
    installation_id TEXT NOT NULL CHECK (installation_id <> ''),
    panel_instance_id TEXT NOT NULL CHECK (panel_instance_id <> ''),
    controller_epoch BIGINT NOT NULL CHECK (controller_epoch > 0),
    lease_id TEXT NOT NULL UNIQUE CHECK (lease_id <> ''),
    issued_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL CHECK (expires_at > issued_at),
    last_verified_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE provider_topologies (
    provider_id TEXT PRIMARY KEY REFERENCES providers(id) ON DELETE RESTRICT,
    cluster_identity TEXT NOT NULL CHECK (cluster_identity <> ''),
    quorum_state TEXT NOT NULL CHECK (quorum_state IN ('quorate', 'standalone', 'unavailable', 'conflict')),
    topology_revision TEXT NOT NULL DEFAULT '',
    observed_at TIMESTAMPTZ NOT NULL
);

-- Accounts, sessions and groups
CREATE SEQUENCE user_numbers MAXVALUE 9007199254740991;

CREATE TABLE users (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    number BIGINT NOT NULL DEFAULT nextval('user_numbers')
        CONSTRAINT users_number_unique UNIQUE
        CONSTRAINT users_number_positive CHECK (number BETWEEN 1 AND 9007199254740991),
    email CITEXT NOT NULL UNIQUE CHECK (email <> '' AND length(email) <= 254),
    last_name TEXT NOT NULL CHECK (last_name <> '' AND length(last_name) <= 100),
    first_name TEXT NOT NULL CHECK (first_name <> '' AND length(first_name) <= 100),
    role TEXT NOT NULL CHECK (role IN ('administrator', 'operator', 'support', 'viewer', 'user')),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'suspended', 'closed')),
    mfa_prompt_acknowledged_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    closed_at TIMESTAMPTZ,
    CHECK ((lifecycle = 'closed') = (closed_at IS NOT NULL))
);
ALTER SEQUENCE user_numbers OWNED BY users.number;

CREATE TRIGGER users_lifecycle_transition
BEFORE UPDATE OF lifecycle ON users
FOR EACH ROW
WHEN (
    OLD.lifecycle = 'closed'
    OR (OLD.lifecycle = 'active' AND NEW.lifecycle NOT IN ('active', 'suspended', 'closed'))
    OR (OLD.lifecycle = 'suspended' AND NEW.lifecycle NOT IN ('active', 'suspended', 'closed'))
)
EXECUTE FUNCTION reject_row_mutation('invalid user lifecycle transition');

CREATE TRIGGER users_closed_immutable
BEFORE UPDATE ON users
FOR EACH ROW
WHEN (OLD.lifecycle = 'closed')
EXECUTE FUNCTION reject_row_mutation('closed user is immutable');

CREATE TABLE user_passwords (
    user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE RESTRICT,
    password_hash TEXT NOT NULL CHECK (password_hash <> ''),
    changed_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE user_ssh_keys (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK (name <> '' AND length(name) <= 80),
    public_key TEXT NOT NULL CHECK (public_key <> '' AND length(public_key) <= 16384),
    fingerprint TEXT NOT NULL CHECK (fingerprint <> '' AND length(fingerprint) <= 128),
    created_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ
);

CREATE UNIQUE INDEX idx_user_ssh_keys_active_name
    ON user_ssh_keys(user_id, lower(name))
    WHERE revoked_at IS NULL;

CREATE UNIQUE INDEX idx_user_ssh_keys_active_fingerprint
    ON user_ssh_keys(user_id, fingerprint)
    WHERE revoked_at IS NULL;

CREATE INDEX idx_user_ssh_keys_owner
    ON user_ssh_keys(user_id, id)
    WHERE revoked_at IS NULL;

CREATE TABLE mfa_credentials (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    principal_kind TEXT NOT NULL CHECK (principal_kind = 'user'),
    principal_id TEXT NOT NULL CHECK (principal_id <> ''),
    seed_ciphertext BYTEA NOT NULL CHECK (octet_length(seed_ciphertext) > 0),
    cipher_version BIGINT NOT NULL CHECK (cipher_version > 0),
    key_version BIGINT NOT NULL CHECK (key_version > 0),
    enabled_at TIMESTAMPTZ NOT NULL,
    last_used_step BIGINT NOT NULL DEFAULT 0 CHECK (last_used_step >= 0),
    UNIQUE (principal_kind, principal_id)
);

CREATE TABLE mfa_recovery_codes (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    credential_id TEXT NOT NULL REFERENCES mfa_credentials(id) ON DELETE RESTRICT,
    code_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(code_hash) = 32),
    created_at TIMESTAMPTZ NOT NULL,
    consumed_at TIMESTAMPTZ
);

CREATE TABLE mfa_enrollment_challenges (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    principal_kind TEXT NOT NULL CHECK (principal_kind = 'user'),
    principal_id TEXT NOT NULL CHECK (principal_id <> ''),
    token_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    seed_ciphertext BYTEA NOT NULL CHECK (octet_length(seed_ciphertext) > 0),
    cipher_version BIGINT NOT NULL CHECK (cipher_version > 0),
    key_version BIGINT NOT NULL CHECK (key_version > 0),
    attempts BIGINT NOT NULL DEFAULT 0 CHECK (attempts >= 0 AND attempts <= 5),
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    UNIQUE (principal_kind, principal_id),
    CHECK (expires_at > created_at)
);

CREATE TABLE web_sessions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    principal_kind TEXT NOT NULL CHECK (principal_kind = 'user'),
    principal_id TEXT NOT NULL CHECK (principal_id <> ''),
    token_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    previous_token_hash BYTEA CHECK (previous_token_hash IS NULL OR octet_length(previous_token_hash) = 32),
    previous_token_expires_at TIMESTAMPTZ,
    previous_csrf_hash BYTEA CHECK (previous_csrf_hash IS NULL OR octet_length(previous_csrf_hash) = 32),
    csrf_hash BYTEA NOT NULL CHECK (octet_length(csrf_hash) = 32),
    created_at TIMESTAMPTZ NOT NULL,
    rotated_at TIMESTAMPTZ NOT NULL,
    last_seen_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    authenticated_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    CHECK ((previous_token_hash IS NULL) = (previous_token_expires_at IS NULL)),
    CHECK ((previous_token_hash IS NULL) = (previous_csrf_hash IS NULL)),
    CHECK (expires_at > created_at)
);

CREATE INDEX idx_web_sessions_principal
    ON web_sessions(principal_kind, principal_id, revoked_at, expires_at);

CREATE INDEX idx_web_sessions_expiry
    ON web_sessions(expires_at);

CREATE UNIQUE INDEX idx_web_sessions_previous_token
    ON web_sessions(previous_token_hash)
    WHERE previous_token_hash IS NOT NULL;

CREATE TABLE api_tokens (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    owner_principal_kind TEXT NOT NULL CHECK (owner_principal_kind = 'user'),
    owner_principal_id TEXT NOT NULL CHECK (owner_principal_id <> ''),
    name TEXT NOT NULL CHECK (name <> ''),
    prefix TEXT NOT NULL UNIQUE CHECK (prefix <> ''),
    token_hash BYTEA NOT NULL UNIQUE CHECK (octet_length(token_hash) = 32),
    role TEXT NOT NULL CHECK (role IN ('administrator', 'operator', 'support', 'viewer', 'user')),
    scopes_json JSONB NOT NULL,
    owner_scope_id TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ,
    last_used_at TIMESTAMPTZ,
    revoked_at TIMESTAMPTZ
);

CREATE INDEX idx_api_tokens_owner
    ON api_tokens(owner_principal_kind, owner_principal_id, revoked_at);

CREATE UNIQUE INDEX idx_api_tokens_active_name
    ON api_tokens(owner_principal_kind, owner_principal_id, name)
    WHERE revoked_at IS NULL;

CREATE TABLE groups (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    creator_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK (name <> '' AND length(name) <= 80),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'owner_unavailable', 'closing', 'closed')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    closed_at TIMESTAMPTZ,
    close_reason TEXT NOT NULL DEFAULT '',
    CHECK ((lifecycle = 'closed') = (closed_at IS NOT NULL)),
    CHECK (lifecycle <> 'closed' OR close_reason <> '')
);

CREATE TRIGGER groups_lifecycle_transition
BEFORE UPDATE OF lifecycle ON groups
FOR EACH ROW
WHEN (
    OLD.lifecycle = 'closed'
    OR (OLD.lifecycle = 'active' AND NEW.lifecycle NOT IN ('active', 'owner_unavailable', 'closing'))
    OR (OLD.lifecycle = 'owner_unavailable' AND NEW.lifecycle NOT IN ('owner_unavailable', 'active'))
    OR (OLD.lifecycle = 'closing' AND NEW.lifecycle NOT IN ('closing', 'closed'))
)
EXECUTE FUNCTION reject_row_mutation('invalid group lifecycle transition');

CREATE TRIGGER groups_closed_immutable
BEFORE UPDATE ON groups
FOR EACH ROW
WHEN (OLD.lifecycle = 'closed')
EXECUTE FUNCTION reject_row_mutation('closed group is immutable');

CREATE TABLE group_memberships (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    role TEXT NOT NULL CHECK (role IN ('owner', 'admin', 'member')),
    generation BIGINT NOT NULL CHECK (generation > 0),
    effective_from TIMESTAMPTZ NOT NULL,
    effective_until TIMESTAMPTZ,
    end_reason TEXT NOT NULL DEFAULT '',
    UNIQUE (group_id, user_id, generation),
    CHECK (effective_until IS NULL OR effective_until > effective_from),
    CHECK ((effective_until IS NULL) = (end_reason = ''))
);

CREATE UNIQUE INDEX idx_group_memberships_current
    ON group_memberships(group_id, user_id)
    WHERE effective_until IS NULL;

CREATE INDEX idx_group_memberships_user_current
    ON group_memberships(user_id, group_id)
    WHERE effective_until IS NULL;

CREATE TRIGGER group_memberships_close_only
BEFORE UPDATE ON group_memberships
FOR EACH ROW
WHEN (
    OLD.group_id <> NEW.group_id
    OR OLD.user_id <> NEW.user_id
    OR OLD.role <> NEW.role
    OR OLD.generation <> NEW.generation
    OR OLD.effective_from <> NEW.effective_from
    OR OLD.effective_until IS NOT NULL
    OR NEW.effective_until IS NULL
    OR NEW.effective_until <= OLD.effective_from
    OR NEW.end_reason = ''
)
EXECUTE FUNCTION reject_row_mutation('group membership history is immutable');

CREATE TRIGGER group_memberships_immutable_delete
BEFORE DELETE ON group_memberships
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('group membership history is immutable');

CREATE TABLE group_invitations (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    invitee_email CITEXT NOT NULL CHECK (invitee_email <> ''),
    inviter_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    state TEXT NOT NULL CHECK (state IN ('pending', 'accepted', 'rejected', 'revoked', 'expired')),
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    responded_at TIMESTAMPTZ,
    invitee_user_id TEXT REFERENCES users(id),
    CHECK (expires_at > created_at),
    CHECK ((state = 'pending') = (responded_at IS NULL)),
    CONSTRAINT group_invitations_registered_target CHECK (state <> 'pending' OR invitee_user_id IS NOT NULL)
);

CREATE UNIQUE INDEX idx_group_invitations_user_pending
    ON group_invitations(group_id, invitee_user_id)
    WHERE state = 'pending';

CREATE TRIGGER group_invitations_terminal
BEFORE UPDATE ON group_invitations
FOR EACH ROW
WHEN (
    OLD.group_id <> NEW.group_id
    OR OLD.invitee_email <> NEW.invitee_email
    OR OLD.invitee_user_id IS DISTINCT FROM NEW.invitee_user_id
    OR OLD.inviter_user_id <> NEW.inviter_user_id
    OR OLD.expires_at <> NEW.expires_at
    OR OLD.created_at <> NEW.created_at
    OR OLD.state <> 'pending'
    OR NEW.state = 'pending'
    OR NEW.responded_at IS NULL
)
EXECUTE FUNCTION reject_row_mutation('group invitation history is immutable');

CREATE TRIGGER group_invitations_immutable_delete
BEFORE DELETE ON group_invitations
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('group invitation history is immutable');

-- Plans and revisions
CREATE TABLE plans (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    name TEXT NOT NULL UNIQUE CHECK (name <> ''),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE plan_drafts (
    plan_id TEXT PRIMARY KEY REFERENCES plans(id) ON DELETE RESTRICT,
    spec_json JSONB NOT NULL
        CHECK (jsonb_typeof(spec_json #> '{system_images,allowed_image_ids}') IS NOT DISTINCT FROM 'array'),
    revision BIGINT NOT NULL CHECK (revision > 0),
    updated_at TIMESTAMPTZ NOT NULL,
    updated_by TEXT NOT NULL CHECK (updated_by <> '')
);

CREATE TABLE plan_revisions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    plan_id TEXT NOT NULL REFERENCES plans(id) ON DELETE RESTRICT,
    revision_number BIGINT NOT NULL CHECK (revision_number > 0),
    source_draft_revision BIGINT NOT NULL CHECK (source_draft_revision > 0),
    spec_json JSONB NOT NULL
        CHECK (jsonb_typeof(spec_json #> '{system_images,allowed_image_ids}') IS NOT DISTINCT FROM 'array'),
    published_at TIMESTAMPTZ NOT NULL,
    published_by TEXT NOT NULL CHECK (published_by <> ''),
    UNIQUE (plan_id, revision_number),
    UNIQUE (plan_id, source_draft_revision)
);

CREATE TRIGGER plan_revisions_immutable
BEFORE UPDATE OR DELETE ON plan_revisions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('plan revision is immutable');

CREATE TABLE plan_revision_retirements (
    revision_id TEXT PRIMARY KEY REFERENCES plan_revisions(id) ON DELETE RESTRICT,
    retired_at TIMESTAMPTZ NOT NULL,
    retired_by TEXT NOT NULL CHECK (retired_by <> ''),
    reason TEXT NOT NULL CHECK (reason <> '')
);

CREATE TRIGGER plan_revision_retirements_immutable
BEFORE UPDATE OR DELETE ON plan_revision_retirements
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('plan revision retirement is immutable');

CREATE TABLE backup_plans (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    name TEXT NOT NULL UNIQUE CHECK (name <> ''),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE backup_plan_drafts (
    plan_id TEXT PRIMARY KEY REFERENCES backup_plans(id) ON DELETE RESTRICT,
    policy_json JSONB NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    updated_at TIMESTAMPTZ NOT NULL,
    updated_by TEXT NOT NULL CHECK (updated_by <> '')
);

CREATE TABLE backup_plan_revisions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    plan_id TEXT NOT NULL REFERENCES backup_plans(id) ON DELETE RESTRICT,
    revision_number BIGINT NOT NULL CHECK (revision_number > 0),
    source_draft_revision BIGINT NOT NULL CHECK (source_draft_revision > 0),
    policy_json JSONB NOT NULL,
    published_at TIMESTAMPTZ NOT NULL,
    published_by TEXT NOT NULL CHECK (published_by <> ''),
    UNIQUE (plan_id, revision_number),
    UNIQUE (plan_id, source_draft_revision)
);

CREATE TRIGGER backup_plan_revisions_immutable
BEFORE UPDATE OR DELETE ON backup_plan_revisions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('BackupPlanRevision is immutable');

CREATE TABLE backup_plan_revision_retirements (
    revision_id TEXT PRIMARY KEY REFERENCES backup_plan_revisions(id) ON DELETE RESTRICT,
    retired_at TIMESTAMPTZ NOT NULL,
    retired_by TEXT NOT NULL CHECK (retired_by <> ''),
    reason TEXT NOT NULL CHECK (reason <> '')
);

CREATE TRIGGER backup_plan_revision_retirements_immutable
BEFORE UPDATE OR DELETE ON backup_plan_revision_retirements
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('BackupPlanRevision retirement is immutable');

-- Servers, ownership and backend bindings
CREATE SEQUENCE server_numbers MAXVALUE 9007199254740991;

CREATE TABLE servers (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    number BIGINT NOT NULL DEFAULT nextval('server_numbers')
        CONSTRAINT servers_number_unique UNIQUE
        CONSTRAINT servers_number_positive CHECK (number BETWEEN 1 AND 9007199254740991),
    availability_zone_id TEXT NOT NULL DEFAULT 'availability_zone_default'
        REFERENCES availability_zones(id) ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK (name <> '' AND length(name) <= 63),
    kind TEXT NOT NULL CHECK (kind IN ('pve_qemu', 'pve_lxc', 'native_qemu')),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('provisioning', 'active', 'destroying', 'error', 'deleted')),
    administrative_state TEXT NOT NULL CHECK (administrative_state IN ('enabled', 'held')),
    suspended BOOLEAN NOT NULL DEFAULT FALSE,
    destructive_lock BOOLEAN NOT NULL DEFAULT FALSE,
    created_at_source TEXT NOT NULL DEFAULT 'platform'
        CHECK (created_at_source IN ('platform', 'administrator_confirmed', 'trusted_import')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    deleted_at TIMESTAMPTZ,
    tombstone_reason TEXT NOT NULL DEFAULT '',
    CHECK ((lifecycle = 'deleted') = (deleted_at IS NOT NULL)),
    CHECK (lifecycle <> 'deleted' OR tombstone_reason <> '')
);
ALTER SEQUENCE server_numbers OWNED BY servers.number;

CREATE INDEX idx_servers_search
    ON servers USING gin (lower(name) gin_trgm_ops, lower(id) gin_trgm_ops, (number::text) gin_trgm_ops);

CREATE INDEX idx_servers_availability_zone
    ON servers(availability_zone_id, id)
    WHERE lifecycle <> 'deleted';

CREATE TRIGGER servers_lifecycle_transition
BEFORE UPDATE OF lifecycle ON servers
FOR EACH ROW
WHEN (
    OLD.lifecycle = 'deleted'
    OR (OLD.lifecycle = 'provisioning' AND NEW.lifecycle NOT IN ('provisioning', 'active', 'destroying', 'error', 'deleted'))
    OR (OLD.lifecycle = 'active' AND NEW.lifecycle NOT IN ('active', 'destroying', 'error'))
    OR (OLD.lifecycle = 'destroying' AND NEW.lifecycle NOT IN ('destroying', 'active', 'error', 'deleted'))
    OR (OLD.lifecycle = 'error' AND NEW.lifecycle NOT IN ('error', 'active', 'destroying', 'deleted'))
)
EXECUTE FUNCTION reject_row_mutation('invalid server lifecycle transition');

CREATE TRIGGER servers_deleted_immutable
BEFORE UPDATE ON servers
FOR EACH ROW
WHEN (OLD.lifecycle = 'deleted')
EXECUTE FUNCTION reject_row_mutation('deleted server tombstone is immutable');

CREATE TABLE server_assignments (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    effective_from TIMESTAMPTZ NOT NULL,
    effective_until TIMESTAMPTZ,
    reason TEXT NOT NULL DEFAULT '',
    actor_id TEXT NOT NULL CHECK (actor_id <> ''),
    cancelled_at TIMESTAMPTZ,
    CONSTRAINT server_assignments_interval CHECK (
        (cancelled_at IS NULL AND (effective_until IS NULL OR effective_until > effective_from))
        OR (cancelled_at IS NOT NULL AND cancelled_at <= effective_from
            AND effective_until IS NOT NULL AND effective_until = effective_from)
    ),
    CONSTRAINT server_assignments_no_overlap EXCLUDE USING gist (
        server_id WITH =,
        tstzrange(effective_from, effective_until, '[)') WITH &&
    )
);

CREATE INDEX idx_server_assignments_owner
    ON server_assignments(owner_id, server_id);

CREATE UNIQUE INDEX idx_server_assignments_current
    ON server_assignments(server_id)
    WHERE effective_until IS NULL;

CREATE FUNCTION enforce_server_assignments_close_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.id <> NEW.id OR OLD.server_id <> NEW.server_id
    OR OLD.owner_id <> NEW.owner_id OR OLD.effective_from <> NEW.effective_from
    OR OLD.reason <> NEW.reason OR OLD.actor_id <> NEW.actor_id
    OR OLD.cancelled_at IS NOT NULL OR NEW.effective_until IS NULL THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'server assignment history is immutable';
    END IF;
    IF NEW.cancelled_at IS NOT NULL OR OLD.effective_until IS NOT NULL THEN
        IF NOT EXISTS (SELECT 1 FROM servers WHERE id = OLD.server_id
            AND lifecycle IN ('destroying', 'deleted'))
        OR (OLD.effective_until IS NOT NULL AND NEW.effective_until > OLD.effective_until)
        OR (NEW.cancelled_at IS NULL AND NEW.effective_until <= OLD.effective_from) THEN
            RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'server assignment can only end early on deletion';
        END IF;
    ELSIF NEW.effective_until <= OLD.effective_from THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'server assignment end must follow its start';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER server_assignments_close_only
BEFORE UPDATE ON server_assignments
FOR EACH ROW EXECUTE FUNCTION enforce_server_assignments_close_only();

CREATE TRIGGER server_assignments_immutable_delete
BEFORE DELETE ON server_assignments
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('server assignment history is immutable');

CREATE TABLE server_delegations (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    group_id TEXT NOT NULL REFERENCES groups(id) ON DELETE RESTRICT,
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    owner_assignment_id TEXT NOT NULL REFERENCES server_assignments(id) ON DELETE RESTRICT,
    grantor_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    grantee_membership_id TEXT NOT NULL REFERENCES group_memberships(id) ON DELETE RESTRICT,
    membership_generation BIGINT NOT NULL CHECK (membership_generation > 0),
    generation BIGINT NOT NULL CHECK (generation > 0),
    actions_json JSONB NOT NULL CHECK (jsonb_typeof(actions_json) = 'array'),
    effective_from TIMESTAMPTZ NOT NULL,
    effective_until TIMESTAMPTZ,
    end_reason TEXT NOT NULL DEFAULT '',
    UNIQUE (grantee_membership_id, server_id, generation),
    CHECK (effective_until IS NULL OR effective_until > effective_from),
    CHECK ((effective_until IS NULL) = (end_reason = ''))
);

CREATE UNIQUE INDEX idx_server_delegations_current
    ON server_delegations(grantee_membership_id, server_id)
    WHERE effective_until IS NULL;

CREATE INDEX idx_server_delegations_server_current
    ON server_delegations(server_id, group_id)
    WHERE effective_until IS NULL;

CREATE TRIGGER server_delegations_close_only
BEFORE UPDATE ON server_delegations
FOR EACH ROW
WHEN (
    OLD.group_id <> NEW.group_id
    OR OLD.server_id <> NEW.server_id
    OR OLD.owner_assignment_id <> NEW.owner_assignment_id
    OR OLD.grantor_user_id <> NEW.grantor_user_id
    OR OLD.grantee_membership_id <> NEW.grantee_membership_id
    OR OLD.membership_generation <> NEW.membership_generation
    OR OLD.generation <> NEW.generation
    OR OLD.actions_json <> NEW.actions_json
    OR OLD.effective_from <> NEW.effective_from
    OR OLD.effective_until IS NOT NULL
    OR NEW.effective_until IS NULL
    OR NEW.effective_until <= OLD.effective_from
    OR NEW.end_reason = ''
)
EXECUTE FUNCTION reject_row_mutation('server delegation history is immutable');

CREATE TRIGGER server_delegations_immutable_delete
BEFORE DELETE ON server_delegations
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('server delegation history is immutable');

CREATE TABLE server_entitlements (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    plan_revision_id TEXT NOT NULL REFERENCES plan_revisions(id) ON DELETE RESTRICT,
    cycle_anchor_utc TIMESTAMPTZ NOT NULL,
    effective_from TIMESTAMPTZ NOT NULL,
    effective_until TIMESTAMPTZ,
    reason TEXT NOT NULL DEFAULT '',
    actor_id TEXT NOT NULL CHECK (actor_id <> ''),
    cancelled_at TIMESTAMPTZ,
    CONSTRAINT server_entitlements_interval CHECK (
        (cancelled_at IS NULL AND (effective_until IS NULL OR effective_until > effective_from))
        OR (cancelled_at IS NOT NULL AND cancelled_at <= effective_from
            AND effective_until IS NOT NULL AND effective_until = effective_from)
    ),
    CONSTRAINT server_entitlements_no_overlap EXCLUDE USING gist (
        server_id WITH =,
        tstzrange(effective_from, effective_until, '[)') WITH &&
    )
);

CREATE UNIQUE INDEX idx_server_entitlements_current
    ON server_entitlements(server_id)
    WHERE effective_until IS NULL;

CREATE FUNCTION enforce_server_entitlements_close_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.id <> NEW.id OR OLD.server_id <> NEW.server_id
    OR OLD.plan_revision_id <> NEW.plan_revision_id OR OLD.cycle_anchor_utc <> NEW.cycle_anchor_utc
    OR OLD.effective_from <> NEW.effective_from OR OLD.reason <> NEW.reason OR OLD.actor_id <> NEW.actor_id
    OR OLD.cancelled_at IS NOT NULL OR NEW.effective_until IS NULL THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'server entitlement history is immutable';
    END IF;
    IF NEW.cancelled_at IS NOT NULL OR OLD.effective_until IS NOT NULL THEN
        IF NOT EXISTS (SELECT 1 FROM servers WHERE id = OLD.server_id
            AND lifecycle IN ('destroying', 'deleted'))
        OR (OLD.effective_until IS NOT NULL AND NEW.effective_until > OLD.effective_until)
        OR (NEW.cancelled_at IS NULL AND NEW.effective_until <= OLD.effective_from) THEN
            RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'server entitlement can only end early on deletion';
        END IF;
    ELSIF NEW.effective_until <= OLD.effective_from THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'server entitlement end must follow its start';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER server_entitlements_close_only
BEFORE UPDATE ON server_entitlements
FOR EACH ROW EXECUTE FUNCTION enforce_server_entitlements_close_only();

CREATE TRIGGER server_entitlements_immutable_delete
BEFORE DELETE ON server_entitlements
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('server entitlement history is immutable');

CREATE TABLE server_backup_plan_assignments (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    backup_plan_revision_id TEXT NOT NULL REFERENCES backup_plan_revisions(id) ON DELETE RESTRICT,
    effective_from TIMESTAMPTZ NOT NULL,
    effective_until TIMESTAMPTZ,
    reason TEXT NOT NULL DEFAULT '',
    actor_id TEXT NOT NULL CHECK (actor_id <> ''),
    CHECK (effective_until IS NULL OR effective_until > effective_from)
);

CREATE UNIQUE INDEX idx_server_backup_plan_assignments_current
    ON server_backup_plan_assignments(server_id)
    WHERE effective_until IS NULL;

CREATE TRIGGER server_backup_plan_assignments_close_only
BEFORE UPDATE ON server_backup_plan_assignments
FOR EACH ROW
WHEN (
    OLD.server_id <> NEW.server_id
    OR OLD.backup_plan_revision_id <> NEW.backup_plan_revision_id
    OR OLD.effective_from <> NEW.effective_from
    OR OLD.reason <> NEW.reason
    OR OLD.actor_id <> NEW.actor_id
    OR OLD.effective_until IS NOT NULL
    OR NEW.effective_until IS NULL
    OR NEW.effective_until <= OLD.effective_from
)
EXECUTE FUNCTION reject_row_mutation('Server Backup Plan assignment history is immutable');

CREATE TRIGGER server_backup_plan_assignments_immutable_delete
BEFORE DELETE ON server_backup_plan_assignments
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Server Backup Plan assignment history is immutable');

CREATE TABLE server_bindings (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    host_id BIGINT NOT NULL,
    generation BIGINT NOT NULL CHECK (generation > 0),
    incarnation_id TEXT NOT NULL CHECK (incarnation_id <> ''),
    backend_kind TEXT NOT NULL CHECK (backend_kind IN ('pve_qemu', 'pve_lxc', 'native_qemu')),
    pve_cluster_identity TEXT,
    pve_guest_type TEXT,
    pve_vmid BIGINT,
    native_domain_uuid TEXT,
    bound_at TIMESTAMPTZ NOT NULL,
    unbound_at TIMESTAMPTZ,
    UNIQUE (server_id, generation),
    CHECK (unbound_at IS NULL OR unbound_at >= bound_at),
    CHECK (
        (backend_kind IN ('pve_qemu', 'pve_lxc')
            AND pve_cluster_identity IS NOT NULL
            AND pve_cluster_identity <> ''
            AND pve_guest_type IN ('qemu', 'lxc')
            AND pve_vmid BETWEEN 100 AND 999999999
            AND native_domain_uuid IS NULL
            AND ((backend_kind = 'pve_qemu' AND pve_guest_type = 'qemu')
                OR (backend_kind = 'pve_lxc' AND pve_guest_type = 'lxc')))
        OR
        (backend_kind = 'native_qemu'
            AND pve_cluster_identity IS NULL
            AND pve_guest_type IS NULL
            AND pve_vmid IS NULL
            AND native_domain_uuid IS NOT NULL
            AND native_domain_uuid <> '')
    ),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX idx_server_bindings_current_server
    ON server_bindings(server_id)
    WHERE unbound_at IS NULL;

CREATE INDEX idx_server_bindings_current_host
    ON server_bindings(host_id)
    WHERE unbound_at IS NULL;

CREATE UNIQUE INDEX idx_server_bindings_current_pve_backend
    ON server_bindings(pve_vmid, pve_guest_type, host_id, provider_id)
    WHERE unbound_at IS NULL AND backend_kind IN ('pve_qemu', 'pve_lxc');

CREATE UNIQUE INDEX idx_server_bindings_current_native_backend
    ON server_bindings(provider_id, native_domain_uuid)
    WHERE unbound_at IS NULL AND backend_kind = 'native_qemu';

CREATE FUNCTION enforce_server_bindings_validate_insert() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    cluster_identity TEXT;
BEGIN
    IF NEW.backend_kind IN ('pve_qemu', 'pve_lxc') THEN
        SELECT host.pve_cluster_identity INTO cluster_identity
        FROM hosts host
        WHERE host.id = NEW.host_id AND host.provider_id = NEW.provider_id;
        IF cluster_identity IS NULL OR cluster_identity = ''
        OR (NEW.pve_cluster_identity IS NOT NULL AND NEW.pve_cluster_identity <> cluster_identity) THEN
            RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'binding PVE cluster identity is invalid';
        END IF;
        NEW.pve_cluster_identity := cluster_identity;
    ELSIF NEW.pve_cluster_identity IS NOT NULL THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'Native binding cannot carry PVE cluster identity';
    END IF;
    IF NOT EXISTS (
        SELECT 1
        FROM servers server
        JOIN providers provider ON provider.id = NEW.provider_id
        WHERE server.id = NEW.server_id
          AND server.kind = NEW.backend_kind
          AND ((provider.kind = 'pve' AND NEW.backend_kind IN ('pve_qemu', 'pve_lxc'))
            OR (provider.kind = 'native_qemu' AND NEW.backend_kind = 'native_qemu'))
    ) OR NEW.generation <> COALESCE(
        (SELECT MAX(existing.generation) + 1 FROM server_bindings existing WHERE existing.server_id = NEW.server_id),
        1
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'binding kind or generation is invalid';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER server_bindings_validate_insert
BEFORE INSERT ON server_bindings
FOR EACH ROW EXECUTE FUNCTION enforce_server_bindings_validate_insert();

CREATE TRIGGER server_bindings_close_only
BEFORE UPDATE ON server_bindings
FOR EACH ROW
WHEN (
    OLD.server_id <> NEW.server_id
    OR OLD.provider_id <> NEW.provider_id
    OR OLD.host_id <> NEW.host_id
    OR OLD.generation <> NEW.generation
    OR OLD.incarnation_id <> NEW.incarnation_id
    OR OLD.backend_kind <> NEW.backend_kind
    OR OLD.pve_cluster_identity IS DISTINCT FROM NEW.pve_cluster_identity
    OR OLD.pve_guest_type IS DISTINCT FROM NEW.pve_guest_type
    OR OLD.pve_vmid IS DISTINCT FROM NEW.pve_vmid
    OR OLD.native_domain_uuid IS DISTINCT FROM NEW.native_domain_uuid
    OR OLD.bound_at <> NEW.bound_at
    OR OLD.unbound_at IS NOT NULL
    OR NEW.unbound_at IS NULL
    OR NEW.unbound_at < OLD.bound_at
)
EXECUTE FUNCTION reject_row_mutation('binding history is immutable');

CREATE TRIGGER server_bindings_immutable_delete
BEFORE DELETE ON server_bindings
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('binding history is immutable');

-- Leave room for a full Host refresh to update rows on their original pages.
CREATE TABLE observed_servers (
    server_id TEXT PRIMARY KEY,
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    power_state TEXT NOT NULL CHECK (power_state IN ('running', 'stopped', 'paused', 'unknown')),
    stale BOOLEAN NOT NULL,
    provider_revision TEXT NOT NULL DEFAULT '',
    observed_json JSONB NOT NULL DEFAULT '{}',
    observed_at TIMESTAMPTZ NOT NULL,
    inventory_observed_at TIMESTAMPTZ,
    FOREIGN KEY (server_id, binding_generation)
        REFERENCES server_bindings(server_id, generation) ON DELETE RESTRICT
) WITH (fillfactor = 45);

-- Operations, dispatch and receipts
CREATE TABLE operations (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    type TEXT NOT NULL CHECK (type <> ''),
    actor_kind TEXT NOT NULL CHECK (actor_kind IN ('user', 'api_token', 'system')),
    actor_id TEXT NOT NULL CHECK (actor_id <> ''),
    actor_role TEXT NOT NULL
        CHECK (actor_role IN ('', 'administrator', 'operator', 'support', 'viewer', 'user')),
    input_json JSONB NOT NULL CHECK (octet_length(input_json::text) <= 65536),
    input_digest TEXT NOT NULL CHECK (input_digest <> ''),
    binding_generation BIGINT NOT NULL DEFAULT 0 CHECK (binding_generation >= 0),
    state TEXT NOT NULL
        CHECK (state IN ('queued', 'running', 'cancel_requested', 'succeeded', 'failed', 'cancelled', 'uncertain')),
    phase TEXT NOT NULL DEFAULT '' CHECK (length(phase) <= 128),
    dispatch_count BIGINT NOT NULL DEFAULT 0 CHECK (dispatch_count >= 0),
    provider_task_ref TEXT NOT NULL DEFAULT '' CHECK (length(provider_task_ref) <= 512),
    retry_of_operation_id TEXT REFERENCES operations(id) ON DELETE RESTRICT,
    cancellation_allowed BOOLEAN NOT NULL DEFAULT FALSE,
    retry_allowed BOOLEAN NOT NULL DEFAULT FALSE,
    reviewed_at TIMESTAMPTZ,
    error_code TEXT NOT NULL DEFAULT '' CHECK (length(error_code) <= 128),
    error_message TEXT NOT NULL DEFAULT '' CHECK (length(error_message) <= 2048),
    created_at TIMESTAMPTZ NOT NULL,
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    history_expired_at TIMESTAMPTZ,
    CHECK (retry_of_operation_id IS NULL OR retry_of_operation_id <> id),
    CHECK (
        (state IN ('succeeded', 'failed', 'cancelled') AND finished_at IS NOT NULL)
        OR (state NOT IN ('succeeded', 'failed', 'cancelled') AND finished_at IS NULL)
    ),
    CHECK (state <> 'queued' OR started_at IS NULL),
    CHECK (state NOT IN ('running', 'cancel_requested', 'uncertain') OR started_at IS NOT NULL),
    CHECK (state <> 'succeeded' OR (error_code = '' AND error_message = '')),
    CHECK (state <> 'failed' OR error_code <> ''),
    CHECK (state <> 'uncertain' OR error_code <> ''),
    CHECK (history_expired_at IS NULL OR
        (state IN ('succeeded', 'failed', 'cancelled') AND history_expired_at >= finished_at))
);

CREATE INDEX idx_image_delete_rejected_copy
    ON operations((input_json ->> 'copy_id'))
    WHERE type = 'image.delete' AND state = 'failed' AND phase = 'node_rejected';

CREATE INDEX idx_operations_dispatch
    ON operations(state, created_at, id)
    WHERE state = 'queued';

CREATE INDEX idx_operations_active
    ON operations(state, started_at, id)
    WHERE state IN ('running', 'cancel_requested', 'uncertain');

CREATE INDEX idx_operations_attention
    ON operations(id)
    WHERE history_expired_at IS NULL AND (state = 'uncertain' OR (state = 'failed' AND reviewed_at IS NULL));

CREATE INDEX idx_operations_created
    ON operations(created_at DESC, id DESC);

CREATE INDEX idx_operations_search
    ON operations USING gin (lower(id || ' ' || type || ' ' || state || ' ' || phase || ' ' ||
        error_code || ' ' || error_message || ' ' || actor_kind) gin_trgm_ops)
    WHERE history_expired_at IS NULL AND finished_at IS NOT NULL;

CREATE INDEX idx_operations_retry_of
    ON operations(retry_of_operation_id)
    WHERE retry_of_operation_id IS NOT NULL;

CREATE INDEX idx_operations_history_retention
    ON operations(finished_at, id)
    WHERE history_expired_at IS NULL AND state IN ('succeeded', 'failed', 'cancelled');

CREATE FUNCTION enforce_operations_terminal_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.state IN ('succeeded', 'failed', 'cancelled')
       AND OLD.history_expired_at IS NULL AND NEW.history_expired_at IS NOT NULL
       AND (to_jsonb(OLD) - 'history_expired_at') = (to_jsonb(NEW) - 'history_expired_at') THEN
        RETURN NEW;
    END IF;
    IF OLD.state = 'failed' AND OLD.reviewed_at IS NULL AND NEW.reviewed_at IS NOT NULL
       AND (to_jsonb(OLD) - 'reviewed_at') = (to_jsonb(NEW) - 'reviewed_at') THEN
        RETURN NEW;
    END IF;
    IF OLD.state IN ('succeeded', 'failed', 'cancelled') THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'terminal operation is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER operations_terminal_immutable
BEFORE UPDATE ON operations
FOR EACH ROW EXECUTE FUNCTION enforce_operations_terminal_immutable();

CREATE TABLE operation_dispatches (
    operation_id TEXT PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    host_id BIGINT NOT NULL,
    installation_id TEXT NOT NULL CHECK (installation_id <> ''),
    protocol TEXT NOT NULL CHECK (protocol IN ('business-v1', 'maintenance-v1')),
    method TEXT NOT NULL CHECK (method <> ''),
    payload_json JSONB NOT NULL CHECK (octet_length(payload_json::text) <= 8388608),
    input_digest TEXT NOT NULL CHECK (input_digest LIKE 'sha256:%' AND length(input_digest) = 71),
    state TEXT NOT NULL
        CHECK (state IN ('prepared', 'sending', 'acknowledged', 'rejected', 'uncertain', 'absent')),
    attempt_count BIGINT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    node_state TEXT NOT NULL DEFAULT ''
        CHECK (node_state IN ('', 'queued', 'running', 'cancel_requested', 'succeeded', 'failed', 'cancelled', 'uncertain')),
    provider_task_ref TEXT NOT NULL DEFAULT '' CHECK (length(provider_task_ref) <= 512),
    error_code TEXT NOT NULL DEFAULT '' CHECK (length(error_code) <= 128),
    node_result_json JSONB NOT NULL DEFAULT 'null' CHECK (
        node_result_json = 'null'::jsonb OR octet_length(node_result_json::text) <= 2097152
    ),
    created_at TIMESTAMPTZ NOT NULL,
    last_attempt_at TIMESTAMPTZ,
    acknowledged_at TIMESTAMPTZ,
    CHECK ((state IN ('acknowledged', 'rejected', 'absent')) = (acknowledged_at IS NOT NULL)),
    CHECK (state <> 'prepared' OR attempt_count = 0),
    FOREIGN KEY (host_id, installation_id) REFERENCES hosts(id, installation_id) ON DELETE RESTRICT
);

CREATE INDEX idx_operation_dispatches_reconcile
    ON operation_dispatches(state, node_state, last_attempt_at, operation_id)
    WHERE state IN ('sending', 'uncertain')
       OR (state = 'acknowledged' AND node_state IN ('queued', 'running', 'cancel_requested', 'uncertain'));

CREATE TRIGGER operation_dispatches_transition
BEFORE UPDATE ON operation_dispatches
FOR EACH ROW
WHEN (
    OLD.operation_id <> NEW.operation_id
    OR OLD.host_id <> NEW.host_id
    OR OLD.installation_id <> NEW.installation_id
    OR OLD.protocol <> NEW.protocol
    OR OLD.method <> NEW.method
    OR OLD.payload_json <> NEW.payload_json
    OR OLD.input_digest <> NEW.input_digest
    OR OLD.created_at <> NEW.created_at
    OR NEW.attempt_count < OLD.attempt_count
    OR (OLD.state = 'prepared' AND NEW.state NOT IN ('prepared', 'sending'))
    OR (OLD.state = 'sending' AND NEW.state NOT IN ('sending', 'acknowledged', 'rejected', 'uncertain'))
    OR (OLD.state = 'uncertain' AND NEW.state NOT IN ('uncertain', 'sending', 'acknowledged', 'rejected', 'absent'))
    OR (OLD.state = 'absent' AND NEW.state NOT IN ('absent', 'rejected'))
    OR OLD.state = 'rejected'
    OR (OLD.state = 'acknowledged' AND (
        NEW.state <> 'acknowledged'
        OR NEW.attempt_count <> OLD.attempt_count
        OR NEW.acknowledged_at <> OLD.acknowledged_at
        OR OLD.node_state IN ('succeeded', 'failed', 'cancelled')
        OR (OLD.node_state = 'running'
            AND NEW.node_state NOT IN ('running', 'cancel_requested', 'succeeded', 'failed', 'cancelled', 'uncertain'))
        OR (OLD.node_state = 'cancel_requested'
            AND NEW.node_state NOT IN ('cancel_requested', 'succeeded', 'failed', 'cancelled', 'uncertain'))
        OR (OLD.node_state = 'uncertain' AND NEW.node_state NOT IN ('uncertain', 'succeeded', 'failed', 'cancelled'))
        OR (OLD.node_state = 'queued'
            AND NEW.node_state NOT IN ('queued', 'running', 'cancel_requested', 'succeeded', 'failed', 'cancelled', 'uncertain'))
        OR (OLD.provider_task_ref <> '' AND NEW.provider_task_ref <> OLD.provider_task_ref
            AND OLD.method <> 'server.reinstall')
        OR (OLD.error_code <> '' AND NEW.error_code <> OLD.error_code
            AND NOT (OLD.node_state = 'uncertain' AND NEW.node_state IN ('uncertain', 'succeeded', 'failed', 'cancelled')))
        OR (OLD.node_result_json <> 'null'::jsonb AND NEW.node_result_json <> OLD.node_result_json)
    ))
)
EXECUTE FUNCTION reject_row_mutation('invalid operation dispatch transition');

CREATE FUNCTION enforce_operations_transition() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.id <> NEW.id
    OR OLD.type <> NEW.type
    OR OLD.actor_kind <> NEW.actor_kind
    OR OLD.actor_id <> NEW.actor_id
    OR OLD.actor_role <> NEW.actor_role
    OR OLD.input_json <> NEW.input_json
    OR OLD.input_digest <> NEW.input_digest
    OR OLD.binding_generation <> NEW.binding_generation
    OR OLD.retry_of_operation_id IS DISTINCT FROM NEW.retry_of_operation_id
    OR OLD.cancellation_allowed <> NEW.cancellation_allowed
    OR OLD.retry_allowed <> NEW.retry_allowed
    OR OLD.created_at <> NEW.created_at
    OR NEW.dispatch_count < OLD.dispatch_count
    OR (OLD.provider_task_ref <> '' AND NEW.provider_task_ref <> OLD.provider_task_ref
        AND OLD.type <> 'server.reinstall')
    OR (OLD.state = 'queued' AND NEW.state NOT IN ('queued', 'running', 'failed', 'cancelled', 'uncertain'))
    OR (OLD.state = 'running'
        AND NEW.state NOT IN ('running', 'cancel_requested', 'succeeded', 'failed', 'cancelled', 'uncertain'))
    OR (OLD.state = 'cancel_requested'
        AND NEW.state NOT IN ('cancel_requested', 'running', 'succeeded', 'failed', 'cancelled', 'uncertain'))
    OR (OLD.state = 'uncertain' AND NEW.state NOT IN ('uncertain', 'running', 'succeeded', 'failed', 'cancelled'))
    OR (OLD.state = 'uncertain' AND NEW.state = 'running'
        AND NOT EXISTS (SELECT 1 FROM node_schedule_occurrences WHERE operation_id = OLD.id)
        AND NOT EXISTS (
            SELECT 1 FROM operation_dispatches dispatch
            WHERE dispatch.operation_id = OLD.id
              AND dispatch.state = 'acknowledged' AND dispatch.node_state = 'succeeded'
        )) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'invalid operation transition';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER operations_transition
BEFORE UPDATE ON operations
FOR EACH ROW EXECUTE FUNCTION enforce_operations_transition();

CREATE TABLE operation_steps (
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    phase TEXT NOT NULL CHECK (phase <> ''),
    state TEXT NOT NULL CHECK (state IN ('started', 'succeeded', 'failed', 'uncertain', 'resolved')),
    detail_json JSONB NOT NULL DEFAULT '{}',
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (operation_id, sequence)
);

CREATE TRIGGER operation_steps_immutable_update
BEFORE UPDATE ON operation_steps
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('operation step is immutable');

CREATE FUNCTION enforce_operation_step_retention() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM operations WHERE id = OLD.operation_id
        AND history_expired_at IS NOT NULL AND state IN ('succeeded', 'failed', 'cancelled')) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'operation history is still retained';
    END IF;
    RETURN OLD;
END;
$$;

CREATE TRIGGER operation_steps_retention_delete
BEFORE DELETE ON operation_steps
FOR EACH ROW EXECUTE FUNCTION enforce_operation_step_retention();

CREATE TABLE operation_resources (
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    resource_kind TEXT NOT NULL CHECK (resource_kind <> ''),
    resource_id TEXT NOT NULL CHECK (resource_id <> ''),
    PRIMARY KEY (operation_id, resource_kind, resource_id)
);

CREATE INDEX idx_operation_resources_resource
    ON operation_resources(resource_kind, resource_id, operation_id);

CREATE INDEX idx_operation_resources_search
    ON operation_resources USING gin (lower(resource_id || ' ' || resource_kind) gin_trgm_ops);

CREATE TRIGGER operation_resources_immutable
BEFORE UPDATE OR DELETE ON operation_resources
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('operation resource is immutable');

CREATE TABLE operation_locks (
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    resource_kind TEXT NOT NULL CHECK (resource_kind <> ''),
    resource_id TEXT NOT NULL CHECK (resource_id <> ''),
    generation BIGINT NOT NULL DEFAULT 0 CHECK (generation >= 0),
    acquired_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (resource_kind, resource_id),
    UNIQUE (operation_id, resource_kind, resource_id)
);

CREATE TRIGGER operation_locks_immutable_update
BEFORE UPDATE ON operation_locks
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('operation lock is immutable');

CREATE FUNCTION enforce_operation_locks_release_terminal_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM operations
        WHERE id = OLD.operation_id AND state IN ('succeeded', 'failed', 'cancelled')
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'active operation lock cannot be released';
    END IF;
    RETURN OLD;
END;
$$;

CREATE TRIGGER operation_locks_release_terminal_only
BEFORE DELETE ON operation_locks
FOR EACH ROW EXECUTE FUNCTION enforce_operation_locks_release_terminal_only();

CREATE TABLE idempotency_records (
    principal_id TEXT NOT NULL CHECK (principal_id <> ''),
    method TEXT NOT NULL CHECK (method <> ''),
    resource_scope TEXT NOT NULL CHECK (resource_scope <> ''),
    key_hash BYTEA NOT NULL CHECK (octet_length(key_hash) >= 32),
    input_digest TEXT NOT NULL CHECK (input_digest <> ''),
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL CHECK (expires_at > created_at),
    PRIMARY KEY (principal_id, method, resource_scope, key_hash)
);

CREATE INDEX idx_idempotency_records_expiry
    ON idempotency_records(expires_at);

CREATE TRIGGER idempotency_records_immutable_update
BEFORE UPDATE ON idempotency_records
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('idempotency record is immutable');

CREATE TABLE command_receipts (
    principal_id TEXT NOT NULL CHECK (principal_id <> ''),
    method TEXT NOT NULL CHECK (method IN ('POST', 'PUT', 'PATCH', 'DELETE')),
    resource_scope TEXT NOT NULL CHECK (resource_scope <> '' AND length(resource_scope) <= 512),
    key_hash BYTEA NOT NULL CHECK (octet_length(key_hash) = 32),
    input_digest TEXT NOT NULL CHECK (input_digest <> ''),
    response_json JSONB NOT NULL CHECK (octet_length(response_json::text) <= 2097152),
    status_code BIGINT NOT NULL CHECK (status_code BETWEEN 200 AND 299),
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (principal_id, method, resource_scope, key_hash),
    CHECK (expires_at > created_at)
);

CREATE INDEX idx_command_receipts_retention
    ON command_receipts(expires_at);

CREATE TABLE operation_secrets (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    direction TEXT NOT NULL CHECK (direction IN ('input', 'output')),
    purpose TEXT NOT NULL
        CHECK (purpose IN (
            'initial_credential', 'rescue_credential', 'password_reset', 'cloud_init',
            'console', 'image_source', 'backup_repository_key'
        )),
    retention TEXT NOT NULL DEFAULT 'until_expiry' CHECK (retention IN ('until_expiry', 'until_replaced')),
    state TEXT NOT NULL CHECK (state IN ('created', 'delivered', 'applied', 'claimed', 'expired')),
    cipher_version BIGINT NOT NULL CHECK (cipher_version > 0),
    key_version BIGINT NOT NULL CHECK (key_version > 0),
    ciphertext BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ CHECK (expires_at > created_at),
    delivered_at TIMESTAMPTZ,
    applied_at TIMESTAMPTZ,
    claimed_at TIMESTAMPTZ,
    CHECK (state <> 'applied' OR direction = 'input'),
    CHECK (state <> 'claimed' OR direction = 'output'),
    CHECK (purpose <> 'password_reset' OR direction = 'input'),
    CHECK (retention <> 'until_replaced'
        OR (direction = 'output' AND purpose = 'initial_credential')),
    CHECK ((state IN ('created', 'delivered') AND octet_length(ciphertext) > 0)
        OR (state IN ('applied', 'claimed', 'expired') AND octet_length(ciphertext) = 0)),
    CHECK (state <> 'delivered' OR delivered_at IS NOT NULL),
    CHECK (state <> 'applied' OR applied_at IS NOT NULL),
    CHECK (state <> 'claimed' OR claimed_at IS NOT NULL),
    CONSTRAINT operation_secret_expiry_required CHECK (expires_at IS NOT NULL OR purpose = 'initial_credential')
);

CREATE UNIQUE INDEX idx_operation_secrets_purpose
    ON operation_secrets(operation_id, direction, purpose);

CREATE INDEX idx_operation_secrets_expiry
    ON operation_secrets(expires_at)
    WHERE state IN ('created', 'delivered');

CREATE FUNCTION enforce_operation_secrets_transition() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT (
        OLD.id = NEW.id
        AND OLD.operation_id = NEW.operation_id
        AND OLD.direction = NEW.direction
        AND OLD.purpose = NEW.purpose
        AND OLD.retention = NEW.retention
        AND OLD.state = NEW.state
        AND OLD.created_at = NEW.created_at
        AND OLD.expires_at IS NOT DISTINCT FROM NEW.expires_at
        AND OLD.delivered_at IS NOT DISTINCT FROM NEW.delivered_at
        AND OLD.applied_at IS NOT DISTINCT FROM NEW.applied_at
        AND OLD.claimed_at IS NOT DISTINCT FROM NEW.claimed_at
        AND OLD.state IN ('created', 'delivered')
        AND EXISTS (
            SELECT 1 FROM credential_key_rotations rotation
            WHERE rotation.outcome = 'pending' AND rotation.phase = 'staged'
              AND rotation.target_version = NEW.key_version
        )
    )
    AND (OLD.id <> NEW.id
        OR OLD.operation_id <> NEW.operation_id
        OR OLD.direction <> NEW.direction
        OR OLD.purpose <> NEW.purpose
        OR OLD.retention <> NEW.retention
        OR OLD.cipher_version <> NEW.cipher_version
        OR OLD.key_version <> NEW.key_version
        OR OLD.created_at <> NEW.created_at
        OR OLD.expires_at IS DISTINCT FROM NEW.expires_at
        OR OLD.state IN ('applied', 'claimed', 'expired')
        OR (OLD.direction = 'input' AND OLD.state = 'created' AND NEW.state NOT IN ('delivered', 'expired'))
        OR (OLD.direction = 'input' AND OLD.state = 'delivered' AND NEW.state NOT IN ('applied', 'expired'))
        OR (OLD.direction = 'output' AND OLD.state = 'created' AND NEW.state NOT IN ('claimed', 'expired'))
        OR (OLD.direction = 'output' AND OLD.state <> 'created')) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'invalid operation secret transition';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER operation_secrets_transition
BEFORE UPDATE ON operation_secrets
FOR EACH ROW EXECUTE FUNCTION enforce_operation_secrets_transition();

-- Placement and reservations
CREATE TABLE resource_reservations (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    host_id BIGINT NOT NULL,
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    vcpus BIGINT NOT NULL CHECK (vcpus >= 0),
    nics BIGINT NOT NULL CHECK (nics >= 0),
    memory_bytes BIGINT NOT NULL CHECK (memory_bytes >= 0),
    storage_bytes BIGINT NOT NULL CHECK (storage_bytes >= 0),
    state TEXT NOT NULL CHECK (state IN ('reserved', 'allocated', 'released', 'uncertain')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    released_at TIMESTAMPTZ,
    UNIQUE (operation_id, host_id, server_id),
    CHECK (state <> 'released' OR released_at IS NOT NULL),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE INDEX idx_resource_reservations_allocated
    ON resource_reservations(host_id, server_id)
    WHERE state = 'allocated';

CREATE TABLE binding_intents (
    operation_id TEXT PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    host_id BIGINT NOT NULL,
    generation BIGINT NOT NULL CHECK (generation > 0),
    incarnation_id TEXT NOT NULL CHECK (incarnation_id <> ''),
    backend_kind TEXT NOT NULL CHECK (backend_kind IN ('pve_qemu', 'pve_lxc', 'native_qemu')),
    pve_guest_type TEXT,
    native_domain_uuid TEXT,
    state TEXT NOT NULL CHECK (state IN ('reserved', 'bound', 'released', 'uncertain')),
    binding_id TEXT REFERENCES server_bindings(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    released_at TIMESTAMPTZ,
    CHECK (
        (backend_kind = 'pve_qemu' AND pve_guest_type = 'qemu' AND native_domain_uuid IS NULL)
        OR (backend_kind = 'pve_lxc' AND pve_guest_type = 'lxc' AND native_domain_uuid IS NULL)
        OR (backend_kind = 'native_qemu' AND pve_guest_type IS NULL AND native_domain_uuid IS NOT NULL)
    ),
    CHECK (
        (state = 'bound' AND binding_id IS NOT NULL)
        OR (state IN ('reserved', 'uncertain') AND binding_id IS NULL)
        OR state = 'released'
    ),
    CHECK (state <> 'released' OR released_at IS NOT NULL),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE INDEX idx_binding_intents_incarnation
    ON binding_intents(incarnation_id);

CREATE UNIQUE INDEX idx_binding_intents_generation
    ON binding_intents(server_id, generation)
    WHERE state <> 'released';

CREATE FUNCTION enforce_binding_intents_incarnation_reuse() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    reused BOOLEAN;
    other_server BOOLEAN;
BEGIN
    SELECT count(*) > 0, bool_or(server_id <> NEW.server_id)
    INTO reused, other_server
    FROM (
        SELECT server_id FROM binding_intents WHERE incarnation_id = NEW.incarnation_id
        UNION ALL
        SELECT server_id FROM server_bindings WHERE incarnation_id = NEW.incarnation_id
    ) history;

    IF NOT reused THEN
        RETURN NEW;
    END IF;
    IF other_server THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'backend incarnation reuse is invalid';
    END IF;

    IF EXISTS (
        SELECT 1 FROM operations WHERE id = NEW.operation_id AND type = 'server.rebind'
    ) THEN
        RETURN NEW;
    END IF;

    -- Only a move of the current backend can carry its incarnation to the next generation.
    IF NOT EXISTS (
        SELECT 1
        FROM operations op
        JOIN server_bindings binding ON binding.server_id = NEW.server_id AND binding.unbound_at IS NULL
        WHERE op.id = NEW.operation_id AND op.type = 'server.migrate'
          AND binding.host_id <> NEW.host_id
          AND binding.generation + 1 = NEW.generation
          AND binding.incarnation_id = NEW.incarnation_id
          AND binding.backend_kind = NEW.backend_kind
          AND (
              (NEW.backend_kind IN ('pve_qemu', 'pve_lxc')
                  AND binding.pve_guest_type = NEW.pve_guest_type
                  AND EXISTS (
                      SELECT 1 FROM hosts source JOIN hosts target USING (pve_cluster_identity)
                      WHERE source.id = binding.host_id AND target.id = NEW.host_id
                  ))
              OR (NEW.backend_kind = 'native_qemu'
                  AND op.input_json ->> 'mode' = 'hybrid'
                  AND EXISTS (
                      SELECT 1 FROM hosts target WHERE target.id = NEW.host_id
                        AND target.provider_id = NEW.provider_id AND target.profile = 'native_qemu'
                  )
                  AND binding.native_domain_uuid = NEW.native_domain_uuid)
          )
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'backend incarnation reuse is invalid';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER binding_intents_incarnation_reuse
BEFORE INSERT ON binding_intents
FOR EACH ROW EXECUTE FUNCTION enforce_binding_intents_incarnation_reuse();

CREATE TRIGGER binding_intents_transition
BEFORE UPDATE ON binding_intents
FOR EACH ROW
WHEN (
    OLD.operation_id <> NEW.operation_id
    OR OLD.server_id <> NEW.server_id
    OR OLD.provider_id <> NEW.provider_id
    OR OLD.host_id <> NEW.host_id
    OR OLD.generation <> NEW.generation
    OR OLD.incarnation_id <> NEW.incarnation_id
    OR OLD.backend_kind <> NEW.backend_kind
    OR OLD.pve_guest_type IS DISTINCT FROM NEW.pve_guest_type
    OR OLD.native_domain_uuid IS DISTINCT FROM NEW.native_domain_uuid
    OR OLD.created_at <> NEW.created_at
    OR (OLD.binding_id IS NOT NULL AND OLD.binding_id IS DISTINCT FROM NEW.binding_id)
    OR (OLD.binding_id IS NULL AND NEW.binding_id IS NOT NULL AND NEW.state <> 'bound')
    OR OLD.state = 'released'
    OR (OLD.state = 'reserved' AND NEW.state NOT IN ('reserved', 'bound', 'released', 'uncertain'))
    OR (OLD.state = 'uncertain' AND NEW.state NOT IN ('uncertain', 'bound', 'released'))
    OR (OLD.state = 'bound' AND NEW.state NOT IN ('bound', 'released'))
)
EXECUTE FUNCTION reject_row_mutation('invalid binding intent transition');

CREATE TABLE backend_allocations (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    scope_key TEXT NOT NULL CHECK (scope_key <> ''),
    kind TEXT NOT NULL CHECK (kind IN ('pve_vmid', 'native_domain_uuid')),
    value TEXT NOT NULL CHECK (value <> ''),
    state TEXT NOT NULL CHECK (state IN ('reserved', 'bound', 'released', 'uncertain')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    released_at TIMESTAMPTZ,
    CHECK (state <> 'released' OR released_at IS NOT NULL)
);

CREATE UNIQUE INDEX idx_backend_allocations_current
    ON backend_allocations(scope_key, kind, value)
    WHERE state <> 'released';

CREATE INDEX idx_backend_allocations_operation
    ON backend_allocations(operation_id)
    WHERE state <> 'released';

CREATE FUNCTION enforce_backend_allocations_scope() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    expected_scope TEXT;
BEGIN
    IF NEW.kind = 'pve_vmid' THEN
        SELECT topology.cluster_identity INTO expected_scope
        FROM provider_topologies topology
        JOIN providers provider ON provider.id = topology.provider_id AND provider.kind = 'pve'
        WHERE topology.provider_id = NEW.provider_id;
    ELSE
        expected_scope := NEW.provider_id;
    END IF;
    IF expected_scope IS NULL
    OR (NEW.scope_key IS NOT NULL AND NEW.scope_key <> expected_scope) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'backend allocation scope is invalid';
    END IF;
    NEW.scope_key := expected_scope;
    RETURN NEW;
END;
$$;

CREATE TRIGGER backend_allocations_scope
BEFORE INSERT ON backend_allocations
FOR EACH ROW EXECUTE FUNCTION enforce_backend_allocations_scope();

CREATE TRIGGER backend_allocations_transition
BEFORE UPDATE ON backend_allocations
FOR EACH ROW
WHEN (
    OLD.id <> NEW.id
    OR OLD.operation_id <> NEW.operation_id
    OR OLD.provider_id <> NEW.provider_id
    OR OLD.scope_key <> NEW.scope_key
    OR OLD.kind <> NEW.kind
    OR OLD.value <> NEW.value
    OR OLD.created_at <> NEW.created_at
    OR OLD.state = 'released'
    OR (OLD.state = 'reserved' AND NEW.state NOT IN ('reserved', 'bound', 'released', 'uncertain'))
    OR (OLD.state = 'uncertain' AND NEW.state NOT IN ('uncertain', 'bound', 'released'))
    OR (OLD.state = 'bound' AND NEW.state NOT IN ('bound', 'released'))
)
EXECUTE FUNCTION reject_row_mutation('invalid backend allocation transition');

CREATE TABLE pve_allocator_leases (
    scope_key TEXT PRIMARY KEY CHECK (scope_key <> ''),
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    acquired_at TIMESTAMPTZ NOT NULL,
    UNIQUE (operation_id)
);

CREATE TABLE guest_credentials (
    source_operation_id TEXT PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    purpose TEXT NOT NULL CHECK (purpose IN ('initial_credential', 'rescue_credential')),
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    username TEXT NOT NULL CHECK (username <> '' AND length(username) <= 128),
    state TEXT NOT NULL CHECK (state IN ('pending', 'applied', 'failed', 'uncertain', 'expired', 'superseded')),
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ CHECK (expires_at > created_at),
    applied_at TIMESTAMPTZ,
    CHECK ((state IN ('applied', 'superseded')) = (applied_at IS NOT NULL)),
    CONSTRAINT guest_credential_expiry_required CHECK (expires_at IS NOT NULL OR purpose = 'initial_credential')
);

CREATE INDEX idx_guest_credentials_pending
    ON guest_credentials(state, expires_at, source_operation_id);

CREATE INDEX idx_guest_credentials_current
    ON guest_credentials(server_id, binding_generation, owner_id, state, applied_at DESC);

CREATE FUNCTION enforce_guest_credentials_identity_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.server_id <> NEW.server_id
    OR OLD.source_operation_id <> NEW.source_operation_id
    OR OLD.owner_id <> NEW.owner_id
    OR OLD.purpose <> NEW.purpose
    OR (OLD.binding_generation <> NEW.binding_generation AND NOT (
        NEW.binding_generation = OLD.binding_generation + 1
        AND EXISTS (SELECT 1 FROM binding_intents intent
            JOIN operations operation ON operation.id = intent.operation_id
            WHERE intent.server_id = NEW.server_id AND intent.generation = NEW.binding_generation
              AND operation.type IN ('server.rebind', 'server.migrate') AND intent.state IN ('reserved', 'uncertain', 'bound'))
    ))
    OR OLD.username <> NEW.username
    OR OLD.created_at <> NEW.created_at
    OR OLD.expires_at IS DISTINCT FROM NEW.expires_at THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'Guest credential identity is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER guest_credentials_identity_immutable
BEFORE UPDATE ON guest_credentials
FOR EACH ROW EXECUTE FUNCTION enforce_guest_credentials_identity_immutable();

-- Native configuration
CREATE TABLE host_default_revisions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    revision BIGINT NOT NULL CHECK (revision > 0),
    defaults_json JSONB NOT NULL CHECK (octet_length(defaults_json::text) <= 4096),
    digest TEXT NOT NULL CHECK (length(digest) = 71 AND substr(digest, 1, 7) = 'sha256:'),
    created_at TIMESTAMPTZ NOT NULL,
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    UNIQUE (host_id, revision),
    UNIQUE (host_id, id)
);

CREATE TRIGGER host_default_revisions_immutable
BEFORE UPDATE OR DELETE ON host_default_revisions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('HostDefaultRevision is immutable');

CREATE TABLE host_default_heads (
    host_id BIGINT PRIMARY KEY,
    committed_revision_id TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    FOREIGN KEY (host_id, committed_revision_id)
        REFERENCES host_default_revisions(host_id, id) ON DELETE RESTRICT
);

CREATE TABLE native_config_revisions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    revision BIGINT NOT NULL CHECK (revision > 0),
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    source TEXT NOT NULL CHECK (source IN (
        'provision', 'adopt', 'configure', 'host_default', 'normalization',
        'runtime_resource', 'reinstall', 'restore', 'migration'
    )),
    source_expression_state TEXT NOT NULL CHECK (source_expression_state IN (
        'source_expression_unavailable', 'trusted_import', 'platform_explicit'
    )),
    source_expression_evidence_digest TEXT NOT NULL CHECK (
        source_expression_evidence_digest = '' OR
        length(source_expression_evidence_digest) = 71
            AND substr(source_expression_evidence_digest, 1, 7) = 'sha256:'
    ),
    config_json JSONB NOT NULL CHECK (octet_length(config_json::text) <= 1048576),
    digest TEXT NOT NULL CHECK (length(digest) = 71 AND substr(digest, 1, 7) = 'sha256:'),
    host_default_revision_id TEXT REFERENCES host_default_revisions(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    UNIQUE (server_id, revision),
    UNIQUE (server_id, id),
    CHECK ((source = 'host_default') = (host_default_revision_id IS NOT NULL)),
    CHECK (
        (source = 'adopt' AND (
            (source_expression_state = 'source_expression_unavailable'
                AND source_expression_evidence_digest = '') OR
            (source_expression_state = 'trusted_import'
                AND source_expression_evidence_digest <> '')
        )) OR
        (source <> 'adopt' AND source_expression_state = 'platform_explicit'
            AND source_expression_evidence_digest = '')
    )
);

CREATE FUNCTION enforce_native_config_revisions_validate_insert() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM servers WHERE id = NEW.server_id AND kind = 'native_qemu') THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'NativeConfigRevision requires a native_qemu Server';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER native_config_revisions_validate_insert
BEFORE INSERT ON native_config_revisions
FOR EACH ROW EXECUTE FUNCTION enforce_native_config_revisions_validate_insert();

CREATE TRIGGER native_config_revisions_immutable
BEFORE UPDATE OR DELETE ON native_config_revisions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('NativeConfigRevision is immutable');

CREATE TABLE native_config_heads (
    server_id TEXT PRIMARY KEY,
    committed_revision_id TEXT NOT NULL,
    committed_provider_digest TEXT NOT NULL CHECK (
        length(committed_provider_digest) = 71 AND substr(committed_provider_digest, 1, 7) = 'sha256:'
    ),
    pending_revision_id TEXT,
    pending_base_revision_id TEXT,
    pending_base_provider_digest TEXT CHECK (
        pending_base_provider_digest IS NULL OR
        length(pending_base_provider_digest) = 71 AND substr(pending_base_provider_digest, 1, 7) = 'sha256:'
    ),
    tracking_policy TEXT NOT NULL CHECK (tracking_policy IN ('pinned', 'follow_host_safe')),
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK ((pending_revision_id IS NULL) = (pending_base_revision_id IS NULL)),
    CHECK ((pending_revision_id IS NULL) = (pending_base_provider_digest IS NULL)),
    FOREIGN KEY (server_id, committed_revision_id)
        REFERENCES native_config_revisions(server_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (server_id, pending_revision_id)
        REFERENCES native_config_revisions(server_id, id) ON DELETE RESTRICT,
    FOREIGN KEY (server_id, pending_base_revision_id)
        REFERENCES native_config_revisions(server_id, id) ON DELETE RESTRICT
);

CREATE TABLE native_config_rollouts (
    operation_id TEXT PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    server_id TEXT NOT NULL,
    pending_revision_id TEXT NOT NULL,
    host_default_revision_id TEXT NOT NULL REFERENCES host_default_revisions(id) ON DELETE RESTRICT,
    continue_action TEXT NOT NULL DEFAULT '' CHECK (continue_action IN ('', 'server.start', 'server.reboot')),
    created_at TIMESTAMPTZ NOT NULL,
    FOREIGN KEY (server_id, pending_revision_id)
        REFERENCES native_config_revisions(server_id, id) ON DELETE RESTRICT
);

CREATE TRIGGER native_config_rollouts_immutable
BEFORE UPDATE OR DELETE ON native_config_rollouts
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Native configuration rollout is immutable');

-- Networks and prefixes
CREATE TABLE reverse_dns_providers (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    name TEXT NOT NULL UNIQUE CHECK (name <> ''),
    driver TEXT NOT NULL CHECK (driver = 'rfc2136'),
    server TEXT NOT NULL CHECK (server <> '' AND length(server) <= 260),
    zone TEXT NOT NULL CHECK (zone LIKE '%.' AND length(zone) <= 254),
    key_name TEXT NOT NULL CHECK (key_name LIKE '%.' AND length(key_name) <= 254),
    algorithm TEXT NOT NULL CHECK (algorithm IN ('hmac-sha256.', 'hmac-sha512.')),
    ttl BIGINT NOT NULL CHECK (ttl BETWEEN 60 AND 86400),
    timeout_seconds BIGINT NOT NULL CHECK (timeout_seconds BETWEEN 1 AND 30),
    approval_required BOOLEAN NOT NULL,
    secret_ciphertext BYTEA NOT NULL CHECK (octet_length(secret_ciphertext) > 0),
    cipher_version BIGINT NOT NULL CHECK (cipher_version > 0),
    key_version BIGINT NOT NULL CHECK (key_version > 0),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'disabled', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE networks (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    name TEXT NOT NULL CHECK (name <> ''),
    kind TEXT NOT NULL CHECK (kind IN ('public', 'private', 'management', 'transfer')),
    topology TEXT NOT NULL CHECK (topology IN ('bridge', 'routed', 'vlan_trunk')),
    vlan_id BIGINT CHECK (vlan_id IS NULL OR vlan_id BETWEEN 1 AND 4094),
    dns_json JSONB NOT NULL DEFAULT '[]',
    counts_toward_allowance BOOLEAN NOT NULL,
    anti_spoofing BOOLEAN NOT NULL,
    firewall BOOLEAN NOT NULL,
    migration BOOLEAN NOT NULL,
    metering BOOLEAN NOT NULL,
    reverse_dns_provider_id TEXT REFERENCES reverse_dns_providers(id) ON DELETE RESTRICT,
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'disabled', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (provider_id, name),
    CHECK (counts_toward_allowance = FALSE OR metering = TRUE),
    CHECK (topology <> 'vlan_trunk' OR vlan_id IS NULL)
);

-- Infrastructure networks remain available to Host management only.
CREATE VIEW server_networks AS
SELECT * FROM networks WHERE lifecycle = 'active' AND kind IN ('public', 'private');

CREATE TABLE network_prefixes (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    availability_zone_id TEXT NOT NULL DEFAULT 'availability_zone_default'
        REFERENCES availability_zones(id) ON DELETE RESTRICT,
    family BIGINT NOT NULL CHECK (family IN (4, 6)),
    prefix CIDR NOT NULL CHECK (family(prefix) = family),
    gateway INET CHECK (gateway IS NULL OR family(gateway) = family),
    allocation_mode TEXT NOT NULL CHECK (allocation_mode IN ('address', 'prefix_delegation')),
    address_assignment_mode TEXT NOT NULL DEFAULT 'individual'
        CHECK (address_assignment_mode IN ('individual', 'whole_24')),
    delegated_prefix_length BIGINT CHECK (
        (allocation_mode = 'address' AND delegated_prefix_length IS NULL)
        OR (allocation_mode = 'prefix_delegation' AND family = 6
            AND delegated_prefix_length > masklen(prefix) AND delegated_prefix_length <= 128)
    ),
    created_at TIMESTAMPTZ NOT NULL,
    deleted_at TIMESTAMPTZ,
    CHECK (address_assignment_mode = 'individual'
        OR (family = 4 AND allocation_mode = 'address'
            AND masklen(prefix) BETWEEN 18 AND 24))
);

CREATE INDEX idx_network_prefixes_availability_zone
    ON network_prefixes(availability_zone_id, family, id);

CREATE TABLE network_prefix_bindings (
    prefix_id TEXT NOT NULL REFERENCES network_prefixes(id) ON DELETE RESTRICT,
    network_id TEXT NOT NULL REFERENCES networks(id) ON DELETE RESTRICT,
    PRIMARY KEY (prefix_id, network_id)
);

CREATE INDEX idx_network_prefix_bindings_network
    ON network_prefix_bindings(network_id, prefix_id);

CREATE VIEW network_prefix_options AS
SELECT prefix.*, binding.network_id
FROM network_prefixes prefix
JOIN network_prefix_bindings binding ON binding.prefix_id = prefix.id;

CREATE TABLE network_ip_ranges (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    prefix_id TEXT NOT NULL REFERENCES network_prefixes(id) ON DELETE RESTRICT,
    first_address INET NOT NULL,
    last_address INET NOT NULL
        CHECK (family(last_address) = family(first_address) AND first_address <= last_address),
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE (prefix_id, first_address, last_address)
);

CREATE TABLE network_ip_reservations (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    prefix_id TEXT NOT NULL REFERENCES network_prefixes(id) ON DELETE RESTRICT,
    first_address INET NOT NULL,
    last_address INET NOT NULL
        CHECK (family(last_address) = family(first_address) AND first_address <= last_address),
    reason TEXT NOT NULL CHECK (reason <> '' AND length(reason) <= 240),
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    created_at TIMESTAMPTZ NOT NULL,
    released_at TIMESTAMPTZ
);

CREATE UNIQUE INDEX idx_network_ip_reservations_current
    ON network_ip_reservations(prefix_id, first_address, last_address)
    WHERE released_at IS NULL;

CREATE TABLE host_network_configurations (
    host_id BIGINT PRIMARY KEY REFERENCES hosts(id),
    observed_json JSONB NOT NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    draft_json JSONB,
    revision BIGINT NOT NULL DEFAULT 0 CHECK (revision >= 0),
    operation_id TEXT REFERENCES operations(id)
);

CREATE TABLE network_host_bindings (
    network_id TEXT NOT NULL REFERENCES networks(id) ON DELETE RESTRICT,
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    bridge_name TEXT NOT NULL CHECK (bridge_name ~ '^[A-Za-z0-9_.:-]+$' AND length(bridge_name) <= 32),
    target_revision TEXT NOT NULL CHECK (target_revision <> ''),
    verified_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (network_id, host_id)
);

CREATE TABLE host_nic_policy_sequences (
    host_id BIGINT PRIMARY KEY REFERENCES hosts(id) ON DELETE RESTRICT,
    generation BIGINT NOT NULL CHECK (generation > 0),
    issued_at TIMESTAMPTZ NOT NULL
);

-- Firewall policies and emergency blocks
CREATE TABLE firewall_policies (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    name TEXT NOT NULL UNIQUE CHECK (name <> ''),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE firewall_policy_revisions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    policy_id TEXT NOT NULL REFERENCES firewall_policies(id) ON DELETE RESTRICT,
    revision_number BIGINT NOT NULL CHECK (revision_number > 0),
    rules_json JSONB NOT NULL CHECK (octet_length(rules_json::text) <= 262144),
    published_at TIMESTAMPTZ NOT NULL,
    published_by TEXT NOT NULL CHECK (published_by <> ''),
    UNIQUE (policy_id, revision_number),
    UNIQUE (id, policy_id)
);

CREATE TRIGGER firewall_policy_revisions_immutable
BEFORE UPDATE OR DELETE ON firewall_policy_revisions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('FirewallPolicyRevision is immutable');

CREATE TABLE firewall_policy_assignments (
    rollout_id TEXT,
    sequence BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    scope_kind TEXT NOT NULL CHECK (scope_kind IN ('host', 'network', 'server', 'nic')),
    scope_id TEXT NOT NULL CHECK (scope_id <> ''),
    revision_id TEXT REFERENCES firewall_policy_revisions(id) ON DELETE RESTRICT,
    assigned_at TIMESTAMPTZ NOT NULL,
    assigned_by TEXT NOT NULL CHECK (assigned_by <> ''),
    local_rules_json JSONB CHECK (local_rules_json IS NULL OR (
        scope_kind = 'nic' AND revision_id IS NULL
        AND jsonb_typeof(local_rules_json) = 'array' AND octet_length(local_rules_json::text) <= 262144
    ))
);

CREATE INDEX idx_firewall_policy_assignments_scope
    ON firewall_policy_assignments(scope_kind, scope_id, sequence DESC);

CREATE TRIGGER firewall_policy_assignments_immutable
BEFORE UPDATE OR DELETE ON firewall_policy_assignments
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('FirewallPolicy assignment is immutable');

CREATE TABLE emergency_network_blocks (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    scope_kind TEXT NOT NULL CHECK (scope_kind IN ('global', 'provider', 'host', 'network', 'server', 'nic')),
    scope_id TEXT NOT NULL,
    deny_json JSONB NOT NULL CHECK (octet_length(deny_json::text) <= 65536),
    reason TEXT NOT NULL CHECK (reason <> '' AND length(reason) <= 1024),
    expires_at TIMESTAMPTZ NOT NULL,
    creator_kind TEXT NOT NULL CHECK (creator_kind IN ('user', 'api_token')),
    creator_id TEXT NOT NULL CHECK (creator_id <> ''),
    creator_role TEXT NOT NULL CHECK (creator_role = 'administrator'),
    approval_required BOOLEAN NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    CHECK ((scope_kind = 'global') = (scope_id = '')),
    CHECK (approval_required = FALSE OR scope_kind = 'global'),
    CHECK (expires_at > created_at)
);

CREATE TRIGGER emergency_network_blocks_immutable
BEFORE UPDATE OR DELETE ON emergency_network_blocks
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('EmergencyNetworkBlock is immutable');

CREATE TABLE emergency_network_block_approvals (
    block_id TEXT PRIMARY KEY REFERENCES emergency_network_blocks(id) ON DELETE RESTRICT,
    approver_kind TEXT NOT NULL CHECK (approver_kind IN ('user', 'api_token')),
    approver_id TEXT NOT NULL CHECK (approver_id <> ''),
    approver_role TEXT NOT NULL CHECK (approver_role = 'administrator'),
    approved_at TIMESTAMPTZ NOT NULL
);

CREATE TRIGGER emergency_network_block_approvals_immutable
BEFORE UPDATE OR DELETE ON emergency_network_block_approvals
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('EmergencyNetworkBlock approval is immutable');

CREATE TABLE emergency_network_block_revocations (
    block_id TEXT PRIMARY KEY REFERENCES emergency_network_blocks(id) ON DELETE RESTRICT,
    actor_kind TEXT NOT NULL CHECK (actor_kind IN ('user', 'api_token')),
    actor_id TEXT NOT NULL CHECK (actor_id <> ''),
    actor_role TEXT NOT NULL CHECK (actor_role = 'administrator'),
    reason TEXT NOT NULL CHECK (reason <> '' AND length(reason) <= 1024),
    revoked_at TIMESTAMPTZ NOT NULL
);

CREATE TRIGGER emergency_network_block_revocations_immutable
BEFORE UPDATE OR DELETE ON emergency_network_block_revocations
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('EmergencyNetworkBlock revocation is immutable');

-- Interfaces, addresses and reverse DNS
CREATE TABLE server_nics (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    network_id TEXT NOT NULL REFERENCES networks(id) ON DELETE RESTRICT,
    device_index BIGINT NOT NULL CHECK (device_index BETWEEN 0 AND 7),
    mac MACADDR NOT NULL,
    firewall_enabled BOOLEAN NOT NULL,
    rate_policy_json JSONB NOT NULL CHECK (octet_length(rate_policy_json::text) <= 1024),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('reserved', 'active', 'released')),
    reservation_operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    activated_at TIMESTAMPTZ,
    allowance_started_at TIMESTAMPTZ CHECK (allowance_started_at IS NULL OR
        (activated_at IS NOT NULL AND allowance_started_at >= activated_at)),
    released_at TIMESTAMPTZ,
    CHECK ((lifecycle = 'active') = (activated_at IS NOT NULL AND released_at IS NULL)),
    CHECK (lifecycle <> 'released' OR released_at IS NOT NULL)
);

CREATE UNIQUE INDEX idx_server_nics_current_mac
    ON server_nics(mac)
    WHERE lifecycle <> 'released';

CREATE UNIQUE INDEX idx_server_nics_current_device
    ON server_nics(server_id, device_index)
    WHERE lifecycle <> 'released';

CREATE INDEX idx_server_nics_reserved_operation
    ON server_nics(reservation_operation_id)
    WHERE lifecycle = 'reserved';

CREATE TABLE tenant_nic_firewall (
    nic_id TEXT PRIMARY KEY REFERENCES server_nics(id) ON DELETE CASCADE,
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    rules_json JSONB NOT NULL
        CHECK (jsonb_typeof(rules_json) = 'array' AND octet_length(rules_json::text) <= 65536),
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    applied_sequence BIGINT NOT NULL DEFAULT 0 CHECK (applied_sequence >= 0 AND applied_sequence <= sequence)
);

CREATE TABLE ipv4_block_allocations (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    network_id TEXT NOT NULL,
    prefix_id TEXT NOT NULL,
    nic_id TEXT NOT NULL REFERENCES server_nics(id) ON DELETE RESTRICT,
    requested_units BIGINT NOT NULL CHECK (requested_units BETWEEN 1 AND 4),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('reserved', 'active', 'released')),
    reservation_operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    activated_at TIMESTAMPTZ,
    released_at TIMESTAMPTZ,
    UNIQUE (id, prefix_id),
    UNIQUE (id, prefix_id, nic_id),
    CHECK ((lifecycle = 'active') = (activated_at IS NOT NULL AND released_at IS NULL)),
    CHECK (lifecycle <> 'released' OR released_at IS NOT NULL),
    FOREIGN KEY (prefix_id, network_id)
        REFERENCES network_prefix_bindings(prefix_id, network_id) ON DELETE RESTRICT
);

CREATE INDEX idx_ipv4_block_allocations_current_nic
    ON ipv4_block_allocations(nic_id, id)
    WHERE lifecycle <> 'released';

CREATE INDEX idx_ipv4_block_allocations_reserved_operation
    ON ipv4_block_allocations(reservation_operation_id, nic_id)
    WHERE lifecycle = 'reserved';

CREATE TABLE ipv4_block_allocation_units (
    allocation_id TEXT NOT NULL,
    prefix_id TEXT NOT NULL,
    unit_prefix CIDR NOT NULL CHECK (family(unit_prefix) = 4 AND masklen(unit_prefix) = 24),
    released_at TIMESTAMPTZ,
    PRIMARY KEY (allocation_id, unit_prefix),
    FOREIGN KEY (allocation_id, prefix_id)
        REFERENCES ipv4_block_allocations(id, prefix_id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX idx_ipv4_block_allocation_units_current
    ON ipv4_block_allocation_units(prefix_id, unit_prefix)
    WHERE released_at IS NULL;

CREATE TABLE nic_placements (
    nic_id TEXT NOT NULL REFERENCES server_nics(id) ON DELETE RESTRICT,
    network_id TEXT NOT NULL REFERENCES networks(id) ON DELETE RESTRICT,
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    bridge_name TEXT NOT NULL CHECK (bridge_name ~ '^[A-Za-z0-9_.:-]+$' AND length(bridge_name) <= 32),
    vlan_id BIGINT CHECK (vlan_id IS NULL OR vlan_id BETWEEN 1 AND 4094),
    capability_revision TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL CHECK (state IN ('reserved', 'active', 'released', 'uncertain')),
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    activated_at TIMESTAMPTZ,
    released_at TIMESTAMPTZ,
    PRIMARY KEY (nic_id, binding_generation, operation_id),
    CHECK ((state = 'active') = (activated_at IS NOT NULL AND released_at IS NULL)),
    CHECK (state <> 'released' OR released_at IS NOT NULL)
);

CREATE INDEX idx_nic_placements_capacity
    ON nic_placements(host_id, bridge_name)
    WHERE state <> 'released';

CREATE UNIQUE INDEX idx_nic_placements_generation
    ON nic_placements(nic_id, binding_generation)
    WHERE state <> 'released';

CREATE INDEX idx_nic_placements_pending_operation
    ON nic_placements(operation_id)
    WHERE state IN ('reserved', 'uncertain');

CREATE FUNCTION enforce_nic_placement_capacity() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    host_nics BIGINT;
    bridge_nics BIGINT;
BEGIN
    IF NEW.state = 'released' THEN
        RETURN NEW;
    END IF;
    IF TG_OP = 'UPDATE'
       AND OLD.state <> 'released'
       AND OLD.host_id = NEW.host_id
       AND OLD.bridge_name = NEW.bridge_name THEN
        RETURN NEW;
    END IF;

    PERFORM pg_advisory_xact_lock(hashtextextended('nic-placement:' || NEW.host_id::text, 0));
    SELECT count(DISTINCT nic_id),
           count(DISTINCT nic_id) FILTER (WHERE bridge_name = NEW.bridge_name)
    INTO host_nics, bridge_nics
    FROM nic_placements
    WHERE host_id = NEW.host_id AND state <> 'released' AND nic_id <> NEW.nic_id;

    IF host_nics >= 1024 THEN
        RAISE EXCEPTION USING ERRCODE = '53000', MESSAGE = 'Host managed NIC capacity exceeded';
    END IF;
    IF bridge_nics >= 1000 THEN
        RAISE EXCEPTION USING ERRCODE = '53000', MESSAGE = 'bridge managed NIC capacity exceeded';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER nic_placements_capacity
BEFORE INSERT OR UPDATE OF state, host_id, bridge_name ON nic_placements
FOR EACH ROW EXECUTE FUNCTION enforce_nic_placement_capacity();

CREATE TABLE ip_assignments (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    network_id TEXT NOT NULL,
    prefix_id TEXT NOT NULL,
    nic_id TEXT NOT NULL REFERENCES server_nics(id) ON DELETE RESTRICT,
    ipv4_block_allocation_id TEXT,
    address INET NOT NULL,
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('reserved', 'active', 'released')),
    reservation_operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    activated_at TIMESTAMPTZ,
    released_at TIMESTAMPTZ,
    CHECK ((lifecycle = 'active') = (activated_at IS NOT NULL AND released_at IS NULL)),
    CHECK (lifecycle <> 'released' OR released_at IS NOT NULL),
    FOREIGN KEY (prefix_id, network_id)
        REFERENCES network_prefix_bindings(prefix_id, network_id) ON DELETE RESTRICT,
    FOREIGN KEY (ipv4_block_allocation_id, prefix_id, nic_id)
        REFERENCES ipv4_block_allocations(id, prefix_id, nic_id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX idx_ip_assignments_current_address
    ON ip_assignments(network_id, address)
    WHERE lifecycle <> 'released';

CREATE UNIQUE INDEX idx_ip_assignments_current_prefix
    ON ip_assignments(prefix_id, address)
    WHERE lifecycle <> 'released';

CREATE INDEX idx_ip_assignments_current_nic
    ON ip_assignments(nic_id, address)
    WHERE lifecycle <> 'released';

CREATE INDEX idx_ip_assignments_search
    ON ip_assignments USING gin (host(address) gin_trgm_ops)
    WHERE lifecycle = 'active';

CREATE INDEX idx_ip_assignments_current_block
    ON ip_assignments(ipv4_block_allocation_id, address)
    WHERE ipv4_block_allocation_id IS NOT NULL AND lifecycle <> 'released';

CREATE INDEX idx_ip_assignments_reserved_operation
    ON ip_assignments(reservation_operation_id, nic_id)
    WHERE lifecycle = 'reserved';

CREATE TABLE prefix_delegations (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    network_id TEXT NOT NULL,
    prefix_id TEXT NOT NULL,
    nic_id TEXT NOT NULL REFERENCES server_nics(id) ON DELETE RESTRICT,
    prefix CIDR NOT NULL CHECK (family(prefix) = 6),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('reserved', 'active', 'released')),
    reservation_operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    activated_at TIMESTAMPTZ,
    released_at TIMESTAMPTZ,
    CHECK ((lifecycle = 'active') = (activated_at IS NOT NULL AND released_at IS NULL)),
    CHECK (lifecycle <> 'released' OR released_at IS NOT NULL),
    FOREIGN KEY (prefix_id, network_id)
        REFERENCES network_prefix_bindings(prefix_id, network_id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX idx_prefix_delegations_current_prefix
    ON prefix_delegations(network_id, prefix)
    WHERE lifecycle <> 'released';

CREATE UNIQUE INDEX idx_prefix_delegations_current_nic
    ON prefix_delegations(nic_id)
    WHERE lifecycle <> 'released';

CREATE INDEX idx_prefix_delegations_reserved_operation
    ON prefix_delegations(reservation_operation_id)
    WHERE lifecycle = 'reserved';

CREATE TABLE reverse_dns_requests (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    nic_id TEXT NOT NULL REFERENCES server_nics(id) ON DELETE RESTRICT,
    assignment_id TEXT NOT NULL REFERENCES ip_assignments(id) ON DELETE RESTRICT,
    provider_id TEXT NOT NULL REFERENCES reverse_dns_providers(id) ON DELETE RESTRICT,
    address INET NOT NULL,
    hostname TEXT NOT NULL CHECK (hostname LIKE '%.' AND length(hostname) <= 254),
    generation BIGINT NOT NULL CHECK (generation > 0),
    state TEXT NOT NULL CHECK (state IN ('pending', 'applying', 'applied', 'rejected', 'failed', 'superseded')),
    requested_by TEXT NOT NULL CHECK (requested_by <> ''),
    requested_at TIMESTAMPTZ NOT NULL,
    reviewed_by TEXT,
    reviewed_at TIMESTAMPTZ,
    review_reason TEXT NOT NULL DEFAULT '' CHECK (length(review_reason) <= 240),
    attempted_at TIMESTAMPTZ,
    applied_at TIMESTAMPTZ,
    error_code TEXT NOT NULL DEFAULT '' CHECK (length(error_code) <= 80),
    UNIQUE (assignment_id, generation),
    CHECK ((reviewed_by IS NULL) = (reviewed_at IS NULL)),
    CHECK ((state = 'applied' AND applied_at IS NOT NULL)
        OR (state <> 'applied' AND (applied_at IS NULL OR state = 'superseded'))),
    CHECK (state <> 'applying' OR attempted_at IS NOT NULL)
);

CREATE UNIQUE INDEX idx_reverse_dns_requests_current
    ON reverse_dns_requests(assignment_id)
    WHERE state IN ('pending', 'applying', 'applied', 'failed');

CREATE INDEX idx_reverse_dns_requests_server
    ON reverse_dns_requests(server_id, requested_at DESC, id);

CREATE INDEX idx_reverse_dns_requests_review
    ON reverse_dns_requests(state, requested_at, id)
    WHERE state IN ('pending', 'failed');

CREATE TRIGGER reverse_dns_requests_transition
BEFORE UPDATE ON reverse_dns_requests
FOR EACH ROW
WHEN (
    OLD.id <> NEW.id
    OR OLD.server_id <> NEW.server_id
    OR OLD.nic_id <> NEW.nic_id
    OR OLD.assignment_id <> NEW.assignment_id
    OR OLD.provider_id <> NEW.provider_id
    OR OLD.address <> NEW.address
    OR OLD.hostname <> NEW.hostname
    OR OLD.generation <> NEW.generation
    OR OLD.requested_by <> NEW.requested_by
    OR OLD.requested_at <> NEW.requested_at
    OR (OLD.state = 'pending' AND NEW.state NOT IN ('pending', 'applying', 'rejected', 'superseded'))
    OR (OLD.state = 'applying' AND NEW.state NOT IN ('applying', 'applied', 'failed', 'superseded'))
    OR (OLD.state IN ('applied', 'rejected') AND NEW.state NOT IN (OLD.state, 'superseded'))
    OR (OLD.state = 'failed' AND NEW.state NOT IN ('failed', 'applying', 'superseded'))
    OR OLD.state = 'superseded'
)
EXECUTE FUNCTION reject_row_mutation('invalid reverse DNS transition');

CREATE TABLE reverse_dns_revocations (
    assignment_id TEXT PRIMARY KEY REFERENCES ip_assignments(id) ON DELETE RESTRICT,
    source_request_id TEXT NOT NULL REFERENCES reverse_dns_requests(id) ON DELETE RESTRICT,
    provider_id TEXT NOT NULL REFERENCES reverse_dns_providers(id) ON DELETE RESTRICT,
    address INET NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending', 'applying', 'applied', 'failed')),
    attempt_count BIGINT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL,
    attempted_at TIMESTAMPTZ,
    applied_at TIMESTAMPTZ,
    error_code TEXT NOT NULL DEFAULT '' CHECK (length(error_code) <= 80),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK ((state = 'pending' AND attempt_count = 0 AND attempted_at IS NULL)
        OR (state <> 'pending' AND attempt_count > 0 AND attempted_at IS NOT NULL)),
    CHECK ((state = 'applied') = (applied_at IS NOT NULL))
);

CREATE INDEX idx_reverse_dns_revocations_due
    ON reverse_dns_revocations(next_attempt_at, assignment_id)
    WHERE state IN ('pending', 'applying', 'failed');

CREATE TRIGGER reverse_dns_revocations_transition
BEFORE UPDATE ON reverse_dns_revocations
FOR EACH ROW
WHEN (
    OLD.assignment_id <> NEW.assignment_id
    OR OLD.source_request_id <> NEW.source_request_id
    OR OLD.provider_id <> NEW.provider_id
    OR OLD.address <> NEW.address
    OR OLD.created_at <> NEW.created_at
    OR NEW.attempt_count < OLD.attempt_count
    OR (OLD.state = 'pending' AND NEW.state NOT IN ('pending', 'applying'))
    OR (OLD.state = 'applying' AND NEW.state NOT IN ('applying', 'applied', 'failed'))
    OR (OLD.state = 'failed' AND NEW.state NOT IN ('failed', 'applying'))
    OR OLD.state = 'applied'
)
EXECUTE FUNCTION reject_row_mutation('invalid reverse DNS revocation transition');

CREATE FUNCTION enqueue_released_address_reverse_dns() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.lifecycle <> 'released' AND NEW.lifecycle = 'released' THEN
        INSERT INTO reverse_dns_revocations (
            assignment_id, source_request_id, provider_id, address, state,
            next_attempt_at, created_at, updated_at
        )
        SELECT OLD.id, request.id, request.provider_id, OLD.address, 'pending',
            NEW.released_at, NEW.released_at, NEW.released_at
        FROM reverse_dns_requests request
        WHERE request.assignment_id = OLD.id AND request.attempted_at IS NOT NULL
        ORDER BY request.generation DESC
        LIMIT 1
        ON CONFLICT (assignment_id) DO NOTHING;

        UPDATE reverse_dns_requests SET state = 'superseded'
        WHERE assignment_id = OLD.id
          AND state IN ('pending', 'applying', 'applied', 'failed');
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER ip_assignments_reverse_dns_release
AFTER UPDATE ON ip_assignments
FOR EACH ROW EXECUTE FUNCTION enqueue_released_address_reverse_dns();

-- PTR cleanup follows the network across pool replacement and shared PVE pools.
CREATE VIEW pending_ptr_addresses AS
SELECT DISTINCT current_pool.id AS prefix_id, revocation.address
FROM reverse_dns_revocations revocation
JOIN ip_assignments assignment ON assignment.id = revocation.assignment_id
JOIN network_prefix_bindings previous ON previous.prefix_id = assignment.prefix_id
JOIN network_prefix_options current_pool ON current_pool.network_id = previous.network_id
    AND current_pool.deleted_at IS NULL AND revocation.address <<= current_pool.prefix
WHERE revocation.state <> 'applied';

-- The allocator and the IP group list use the same /24 availability rules.
CREATE VIEW ipv4_pool_units AS
SELECT pool.id AS prefix_id, unit.prefix, claim.allocation_id IS NOT NULL AS allocated,
    claim.allocation_id IS NULL
    AND COALESCE(imported.ranges @> int8range(unit.base + 2, unit.base + 255), FALSE)
    AND NOT EXISTS (
        SELECT FROM ip_assignments a WHERE a.prefix_id = pool.id
            AND a.lifecycle <> 'released' AND a.address <<= unit.prefix)
    AND NOT EXISTS (
        SELECT FROM pending_ptr_addresses ptr WHERE ptr.prefix_id = pool.id AND ptr.address <<= unit.prefix)
    AND NOT EXISTS (
        SELECT FROM network_ip_reservations r WHERE r.prefix_id = pool.id AND r.released_at IS NULL
            AND r.created_by <> 'system' AND r.first_address <= broadcast(unit.prefix)
            AND r.last_address >= network(unit.prefix)) AS available
FROM network_prefixes pool
CROSS JOIN LATERAL (
    SELECT range_agg(int8range(first_address - inet '0.0.0.0', last_address - inet '0.0.0.0', '[]')) AS ranges
    FROM network_ip_ranges WHERE prefix_id = pool.id AND family(first_address) = 4
) imported
CROSS JOIN LATERAL generate_series(0, (1 << (24 - masklen(pool.prefix))) - 1) AS n(i)
CROSS JOIN LATERAL (
    SELECT set_masklen(pool.prefix::inet + n.i * 256, 24)::cidr AS prefix,
           (pool.prefix - inet '0.0.0.0') + n.i * 256 AS base
) unit
LEFT JOIN ipv4_block_allocation_units claim ON claim.prefix_id = pool.id
    AND claim.unit_prefix = unit.prefix AND claim.released_at IS NULL
WHERE pool.address_assignment_mode = 'whole_24' AND pool.deleted_at IS NULL;

-- Storage and volumes
CREATE TABLE storage_pools (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    host_id BIGINT,
    name TEXT NOT NULL CHECK (name <> ''),
    shared BOOLEAN NOT NULL,
    backend_identity TEXT NOT NULL CHECK (backend_identity <> ''),
    capacity_bytes BIGINT NOT NULL CHECK (capacity_bytes >= 0),
    capabilities TEXT[] NOT NULL DEFAULT '{}',
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'disabled', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK ((shared = TRUE AND host_id IS NULL) OR (shared = FALSE AND host_id IS NOT NULL)),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE INDEX idx_storage_pools_provider_page
    ON storage_pools(provider_id, id);

CREATE UNIQUE INDEX idx_storage_pools_shared_identity
    ON storage_pools(provider_id, backend_identity)
    WHERE shared = TRUE;

CREATE UNIQUE INDEX idx_storage_pools_local_identity
    ON storage_pools(provider_id, host_id, backend_identity)
    WHERE shared = FALSE;

CREATE FUNCTION enforce_storage_pools_require_pve() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM providers WHERE id = NEW.provider_id AND kind = 'pve') THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'StoragePool requires a PVE Provider';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER storage_pools_require_pve
BEFORE INSERT ON storage_pools
FOR EACH ROW EXECUTE FUNCTION enforce_storage_pools_require_pve();

CREATE TABLE storage_locations (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    host_id BIGINT NOT NULL,
    name TEXT NOT NULL CHECK (name <> ''),
    root_path TEXT NOT NULL CHECK (root_path LIKE '/%' AND root_path <> '/'),
    mount_identity TEXT NOT NULL CHECK (mount_identity LIKE 'sha256:%' AND length(mount_identity) = 71),
    filesystem TEXT NOT NULL CHECK (filesystem <> '' AND length(filesystem) <= 64),
    device TEXT NOT NULL CHECK (device <> '' AND length(device) <= 128),
    active BOOLEAN NOT NULL,
    capacity_bytes BIGINT NOT NULL CHECK (capacity_bytes >= 0),
    used_bytes BIGINT NOT NULL CHECK (used_bytes >= 0),
    available_bytes BIGINT NOT NULL CHECK (available_bytes >= 0),
    qualification_json JSONB NOT NULL,
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'disabled', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    observed_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (host_id, name),
    UNIQUE (host_id, root_path),
    UNIQUE (host_id, mount_identity, root_path),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE INDEX idx_storage_locations_provider_page
    ON storage_locations(provider_id, id);

CREATE INDEX idx_storage_locations_host_page
    ON storage_locations(host_id, id);

CREATE FUNCTION enforce_storage_locations_require_native() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM hosts host JOIN providers provider ON provider.id = host.provider_id
        WHERE host.id = NEW.host_id AND host.provider_id = NEW.provider_id
          AND host.profile = 'native_qemu' AND provider.kind = 'native_qemu'
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'StorageLocation requires a Native Host';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER storage_locations_require_native
BEFORE INSERT ON storage_locations
FOR EACH ROW EXECUTE FUNCTION enforce_storage_locations_require_native();

CREATE TABLE volumes (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    storage_pool_id TEXT REFERENCES storage_pools(id) ON DELETE RESTRICT,
    storage_location_id TEXT REFERENCES storage_locations(id) ON DELETE RESTRICT,
    binding_generation BIGINT NOT NULL DEFAULT 0 CHECK (binding_generation >= 0),
    backend_object_id TEXT NOT NULL DEFAULT '',
    object_path TEXT NOT NULL DEFAULT '',
    source_kind TEXT NOT NULL CHECK (source_kind IN ('pve_managed', 'file')),
    ownership_marker TEXT NOT NULL CHECK (ownership_marker <> ''),
    format TEXT NOT NULL CHECK (format IN ('qcow2', 'raw', 'pve_managed')),
    role TEXT NOT NULL CHECK (role IN ('system', 'data', 'cloud_init', 'nvram')),
    device_index BIGINT NOT NULL DEFAULT 0 CHECK (device_index BETWEEN 0 AND 32),
    size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
    allocated_bytes BIGINT NOT NULL CHECK (allocated_bytes >= 0),
    backing_state TEXT NOT NULL CHECK (backing_state IN ('none', 'mapped', 'protected')),
    backing_chain_json JSONB NOT NULL CHECK (jsonb_typeof(backing_chain_json) = 'array'),
    bitmaps_json JSONB NOT NULL CHECK (jsonb_typeof(bitmaps_json) = 'array'),
    pending_size_bytes BIGINT CHECK (pending_size_bytes IS NULL OR pending_size_bytes >= 0),
    resize_operation_id TEXT REFERENCES operations(id) ON DELETE RESTRICT,
    resize_state TEXT CHECK (resize_state IS NULL OR resize_state IN ('reserved', 'uncertain')),
    lifecycle TEXT NOT NULL
        CHECK (lifecycle IN ('reserved', 'active', 'detached', 'released', 'deleted', 'uncertain')),
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    deleted_at TIMESTAMPTZ,
    CHECK ((lifecycle IN ('released', 'deleted')) = (deleted_at IS NOT NULL)),
    CHECK ((storage_pool_id IS NULL) <> (storage_location_id IS NULL)),
    CHECK ((storage_pool_id IS NOT NULL AND source_kind = 'pve_managed')
        OR (storage_location_id IS NOT NULL AND source_kind = 'file')),
    CHECK (storage_location_id IS NULL OR backend_object_id = ''),
    CHECK (storage_pool_id IS NULL OR object_path = ''),
    CHECK (storage_location_id IS NULL OR object_path <> ''),
    CHECK ((backing_state = 'mapped') = (jsonb_array_length(backing_chain_json) > 0)),
    CHECK (storage_location_id IS NOT NULL OR (
        backing_state = 'none' AND jsonb_array_length(backing_chain_json) = 0
        AND jsonb_array_length(bitmaps_json) = 0)),
    CHECK (format <> 'raw' OR (
        backing_state = 'none' AND jsonb_array_length(backing_chain_json) = 0
        AND jsonb_array_length(bitmaps_json) = 0)),
    CHECK (
        (role IN ('system', 'nvram') AND device_index = 0)
        OR (role = 'data' AND device_index BETWEEN 1 AND 31)
        OR (role = 'cloud_init' AND device_index = 32 AND format = 'raw')
    ),
    CHECK (
        (pending_size_bytes IS NULL AND resize_operation_id IS NULL AND resize_state IS NULL)
        OR (pending_size_bytes IS NOT NULL AND resize_operation_id IS NOT NULL
            AND resize_state IS NOT NULL AND lifecycle = 'active')
    ),
    CHECK (
        (lifecycle = 'reserved' AND binding_generation = 0)
        OR (lifecycle = 'released' AND binding_generation = 0)
        OR (lifecycle NOT IN ('reserved', 'released') AND binding_generation > 0)
    )
);

CREATE UNIQUE INDEX idx_volumes_current_pve_backend
    ON volumes(storage_pool_id, backend_object_id)
    WHERE lifecycle <> 'deleted' AND backend_object_id <> '';

CREATE UNIQUE INDEX idx_volumes_current_native_object
    ON volumes(storage_location_id, object_path)
    WHERE lifecycle <> 'deleted' AND object_path <> '';

CREATE INDEX idx_volumes_binding
    ON volumes(server_id, binding_generation);

CREATE INDEX idx_volumes_pool_capacity ON volumes(storage_pool_id)
    WHERE storage_pool_id IS NOT NULL AND lifecycle NOT IN ('released', 'deleted');

CREATE INDEX idx_volumes_location_capacity ON volumes(storage_location_id)
    WHERE storage_location_id IS NOT NULL AND lifecycle NOT IN ('released', 'deleted');

CREATE TABLE pve_import_disks (
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    device TEXT NOT NULL CHECK (device <> '' AND length(device) <= 32),
    volume_id TEXT NOT NULL REFERENCES volumes(id) ON DELETE RESTRICT,
    backend_object_id TEXT NOT NULL CHECK (backend_object_id <> '' AND length(backend_object_id) <= 512),
    PRIMARY KEY (operation_id, device),
    UNIQUE (volume_id)
);

CREATE TRIGGER pve_import_disks_immutable
BEFORE UPDATE OR DELETE ON pve_import_disks
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('PVE import disk mapping is immutable');

CREATE TABLE native_import_volumes (
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    device TEXT NOT NULL CHECK (device <> '' AND length(device) <= 32),
    volume_id TEXT NOT NULL REFERENCES volumes(id) ON DELETE RESTRICT,
    PRIMARY KEY (operation_id, device),
    UNIQUE (volume_id)
);

CREATE TRIGGER native_import_volumes_immutable
BEFORE UPDATE OR DELETE ON native_import_volumes
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Native import Volume mapping is immutable');

CREATE TABLE pve_placement_volumes (
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    volume_id TEXT NOT NULL REFERENCES volumes(id) ON DELETE RESTRICT,
    source_pool_id TEXT NOT NULL REFERENCES storage_pools(id) ON DELETE RESTRICT,
    target_pool_id TEXT NOT NULL REFERENCES storage_pools(id) ON DELETE RESTRICT,
    backend_identity TEXT NOT NULL CHECK (backend_identity <> ''),
    PRIMARY KEY (operation_id, volume_id)
);

CREATE TRIGGER pve_placement_volumes_immutable
BEFORE UPDATE OR DELETE ON pve_placement_volumes
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('PVE placement Volume mapping is immutable');

CREATE TABLE plan_disk_growth (
    configuration_id TEXT PRIMARY KEY REFERENCES operations(id),
    volume_id TEXT NOT NULL UNIQUE REFERENCES volumes(id),
    requested_size BIGINT NOT NULL CHECK (requested_size > 0)
);

-- Images, media and rescue sessions
CREATE TABLE image_subscriptions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    name TEXT NOT NULL CHECK (name <> ''),
    base_url TEXT NOT NULL CHECK (base_url LIKE 'https://%'),
    public_key BYTEA NOT NULL CHECK (octet_length(public_key) = 32),
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    accepted_sequence BIGINT NOT NULL DEFAULT 0 CHECK (accepted_sequence >= 0),
    manifest_digest TEXT CHECK (manifest_digest LIKE 'sha256:%' AND length(manifest_digest) = 71),
    checked_at TIMESTAMPTZ,
    synced_at TIMESTAMPTZ,
    sync_failed BOOLEAN NOT NULL DEFAULT FALSE,
    CHECK ((accepted_sequence = 0) = (manifest_digest IS NULL)),
    CHECK ((accepted_sequence = 0) = (synced_at IS NULL))
);

-- Deployment configuration must not take ownership of an imported source.
CREATE UNIQUE INDEX idx_image_subscriptions_name ON image_subscriptions(name) WHERE id <> 'official';
CREATE UNIQUE INDEX idx_image_subscriptions_url ON image_subscriptions(base_url) WHERE id <> 'official';

CREATE TABLE catalog_images (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    name TEXT NOT NULL CHECK (name <> ''),
    kind TEXT NOT NULL CHECK (kind IN ('bootable', 'install_media')),
    subscription_id TEXT REFERENCES image_subscriptions(id),
    upstream_key TEXT CHECK (
        upstream_key IS NULL OR upstream_key ~ '^[a-z0-9][a-z0-9-]{0,63}$'
    ),
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    current_revision_id TEXT,
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE NULLS NOT DISTINCT (name, subscription_id),
    UNIQUE (subscription_id, upstream_key),
    CHECK ((subscription_id IS NULL) = (upstream_key IS NULL)),
    CHECK (subscription_id IS NOT NULL OR current_revision_id IS NULL)
);

CREATE INDEX idx_catalog_images_kind_lifecycle
    ON catalog_images(kind, lifecycle, id);

CREATE FUNCTION enforce_subscribed_image() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.upstream_key IS NOT NULL THEN
            RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'subscription image cannot be deleted';
        END IF;
        RETURN OLD;
    END IF;
    IF OLD.subscription_id IS DISTINCT FROM NEW.subscription_id
    OR OLD.upstream_key IS DISTINCT FROM NEW.upstream_key
    OR (OLD.upstream_key IS NOT NULL AND (
        OLD.id <> NEW.id
        OR OLD.name <> NEW.name
        OR OLD.kind <> NEW.kind
        OR OLD.created_at <> NEW.created_at
    )) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'subscription image is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER catalog_images_subscription_update
BEFORE UPDATE ON catalog_images
FOR EACH ROW EXECUTE FUNCTION enforce_subscribed_image();

CREATE TRIGGER catalog_images_subscription_delete
BEFORE DELETE ON catalog_images
FOR EACH ROW EXECUTE FUNCTION enforce_subscribed_image();

CREATE TABLE image_revisions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    image_id TEXT NOT NULL REFERENCES catalog_images(id) ON DELETE RESTRICT,
    revision_number BIGINT NOT NULL CHECK (revision_number > 0),
    digest TEXT NOT NULL DEFAULT '' CHECK (digest = '' OR (digest LIKE 'sha256:%' AND length(digest) = 71)),
    size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
    format TEXT NOT NULL CHECK (format IN ('qcow2', 'raw', 'iso', 'pve_template')),
    contract_json JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    retired_at TIMESTAMPTZ,
    CHECK ((digest = '' AND size_bytes = 0) OR (digest <> '' AND size_bytes > 0)),
    UNIQUE (image_id, revision_number),
    UNIQUE (image_id, id)
);

-- Each image points back to one of its own revisions.
ALTER TABLE catalog_images
    ADD CONSTRAINT fk_catalog_images_current
    FOREIGN KEY (id, current_revision_id) REFERENCES image_revisions(image_id, id) ON DELETE RESTRICT;

CREATE INDEX idx_image_revisions_digest
    ON image_revisions(digest)
    WHERE digest <> '';

CREATE UNIQUE INDEX idx_image_revisions_image_digest
    ON image_revisions(image_id, digest)
    WHERE digest <> '';

CREATE FUNCTION enforce_image_revisions_content_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.id <> NEW.id
    OR OLD.image_id <> NEW.image_id
    OR OLD.revision_number <> NEW.revision_number
    OR OLD.format <> NEW.format
    OR OLD.contract_json <> NEW.contract_json
    OR OLD.created_at <> NEW.created_at
    OR OLD.created_by <> NEW.created_by
    OR OLD.retired_at IS NOT NULL THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'image revision is immutable';
    END IF;
    IF OLD.digest <> NEW.digest OR OLD.size_bytes <> NEW.size_bytes THEN
        IF OLD.digest <> '' OR OLD.size_bytes <> 0
        OR NEW.digest = '' OR NEW.size_bytes <= 0
        OR NEW.retired_at IS NOT NULL THEN
            RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'image revision content can only be sealed once';
        END IF;
    ELSIF NEW.retired_at IS NULL THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'image revision is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER image_revisions_content_immutable
BEFORE UPDATE ON image_revisions
FOR EACH ROW EXECUTE FUNCTION enforce_image_revisions_content_immutable();

CREATE TABLE image_revision_sources (
    revision_id TEXT PRIMARY KEY REFERENCES image_revisions(id) ON DELETE RESTRICT,
    expected_digest TEXT NOT NULL DEFAULT '' CHECK (
        expected_digest = '' OR (expected_digest LIKE 'sha256:%' AND length(expected_digest) = 71)
    ),
    media_type TEXT NOT NULL DEFAULT '' CHECK (length(media_type) <= 255),
    source_url_ciphertext BYTEA NOT NULL CHECK (octet_length(source_url_ciphertext) > 0),
    cipher_version BIGINT NOT NULL CHECK (cipher_version > 0),
    key_version BIGINT NOT NULL CHECK (key_version > 0),
    checked_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE image_copies (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    revision_id TEXT NOT NULL REFERENCES image_revisions(id) ON DELETE RESTRICT,
    storage_pool_id TEXT REFERENCES storage_pools(id) ON DELETE RESTRICT,
    storage_location_id TEXT REFERENCES storage_locations(id) ON DELETE RESTRICT,
    backend_kind TEXT NOT NULL
        CHECK (backend_kind IN ('pve_template', 'pve_media', 'native_base', 'native_media')),
    pve_guest_type TEXT,
    pve_template_vmid BIGINT,
    pve_system_disk TEXT,
    pve_media_volume_id TEXT,
    native_object_path TEXT,
    state TEXT NOT NULL CHECK (state IN ('staging', 'ready', 'missing', 'failed', 'deleting')),
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    delete_operation_id TEXT UNIQUE REFERENCES operations(id) ON DELETE RESTRICT,
    verified_at TIMESTAMPTZ,
    checked_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (revision_id, storage_pool_id),
    UNIQUE (revision_id, storage_location_id),
    CHECK ((state = 'deleting') = (delete_operation_id IS NOT NULL)),
    CHECK ((storage_pool_id IS NULL) <> (storage_location_id IS NULL)),
    CHECK (
        (backend_kind = 'pve_template' AND storage_pool_id IS NOT NULL AND storage_location_id IS NULL
            AND pve_media_volume_id IS NULL AND native_object_path IS NULL AND (
            (state IN ('staging', 'failed') AND pve_guest_type = 'qemu'
                AND pve_template_vmid IS NULL AND pve_system_disk IS NULL)
            OR (pve_guest_type IN ('qemu', 'lxc')
                AND pve_template_vmid BETWEEN 100 AND 999999999 AND pve_system_disk IS NOT NULL)
        ))
        OR (backend_kind = 'pve_media' AND pve_guest_type IS NULL
            AND pve_template_vmid IS NULL AND pve_system_disk IS NULL
            AND ((state IN ('staging', 'failed') AND pve_media_volume_id IS NULL)
                OR (pve_media_volume_id IS NOT NULL AND pve_media_volume_id <> ''))
            AND native_object_path IS NULL)
        OR (backend_kind IN ('native_base', 'native_media') AND storage_pool_id IS NULL
            AND storage_location_id IS NOT NULL AND pve_guest_type IS NULL
            AND pve_template_vmid IS NULL AND pve_system_disk IS NULL
            AND pve_media_volume_id IS NULL
            AND native_object_path IS NOT NULL AND native_object_path <> '')
    )
);

CREATE TABLE volume_image_refs (
    volume_id TEXT PRIMARY KEY REFERENCES volumes(id) ON DELETE RESTRICT,
    image_copy_id TEXT NOT NULL REFERENCES image_copies(id) ON DELETE RESTRICT
);

CREATE TABLE server_media_assignments (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    slot BIGINT NOT NULL CHECK (slot BETWEEN 0 AND 3),
    image_copy_id TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('mounting', 'mounted', 'ejecting', 'uncertain', 'ejected', 'failed')),
    mount_operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    eject_operation_id TEXT REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    mounted_at TIMESTAMPTZ,
    ejected_at TIMESTAMPTZ,
    active_image_copy_id TEXT GENERATED ALWAYS AS (
        CASE WHEN state NOT IN ('ejected', 'failed') THEN image_copy_id END
    ) STORED,
    CHECK ((state IN ('ejecting', 'ejected') AND eject_operation_id IS NOT NULL)
        OR (state NOT IN ('ejecting', 'ejected') AND eject_operation_id IS NULL)
        OR state = 'uncertain'),
    CHECK ((state = 'mounted') = (mounted_at IS NOT NULL AND ejected_at IS NULL)
        OR state IN ('mounting', 'ejecting', 'uncertain', 'ejected')),
    CHECK ((state = 'ejected') = (ejected_at IS NOT NULL) OR state <> 'ejected'),
    FOREIGN KEY (server_id, binding_generation)
        REFERENCES server_bindings(server_id, generation) ON DELETE RESTRICT,
    CONSTRAINT fk_server_media_assignments_active_copy
        FOREIGN KEY (active_image_copy_id)
        REFERENCES image_copies(id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX idx_server_media_current_slot
    ON server_media_assignments(server_id, slot)
    WHERE state NOT IN ('ejected', 'failed');

CREATE INDEX idx_media_active_image_copy
    ON server_media_assignments(active_image_copy_id)
    WHERE active_image_copy_id IS NOT NULL;

CREATE FUNCTION enforce_server_media_assignments_transition() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.id <> NEW.id
    OR OLD.server_id <> NEW.server_id
    OR (OLD.binding_generation <> NEW.binding_generation AND NOT (
        NEW.binding_generation = OLD.binding_generation + 1
        AND EXISTS (SELECT 1 FROM binding_intents intent
            JOIN operations operation ON operation.id = intent.operation_id
            WHERE intent.server_id = NEW.server_id AND intent.generation = NEW.binding_generation
              AND operation.type IN ('server.rebind', 'server.migrate') AND intent.state IN ('reserved', 'uncertain', 'bound'))
    ))
    OR OLD.slot <> NEW.slot
    OR OLD.image_copy_id <> NEW.image_copy_id
    OR OLD.mount_operation_id <> NEW.mount_operation_id
    OR (OLD.eject_operation_id IS NOT NULL AND OLD.eject_operation_id <> NEW.eject_operation_id)
    OR OLD.created_at <> NEW.created_at
    OR OLD.state = 'ejected'
    OR (OLD.state = 'mounting' AND NEW.state NOT IN ('mounting', 'mounted', 'uncertain', 'failed'))
    OR (OLD.state = 'mounted' AND NEW.state NOT IN ('mounted', 'ejecting', 'uncertain'))
    OR (OLD.state = 'ejecting' AND NEW.state NOT IN ('ejecting', 'ejected', 'uncertain'))
    OR (OLD.state = 'uncertain' AND NEW.state NOT IN ('uncertain', 'mounted', 'ejected', 'failed'))
    OR OLD.state = 'failed' THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'invalid Server media transition';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER server_media_assignments_transition
BEFORE UPDATE ON server_media_assignments
FOR EACH ROW EXECUTE FUNCTION enforce_server_media_assignments_transition();

CREATE TABLE rescue_sessions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    image_revision_id TEXT NOT NULL REFERENCES image_revisions(id) ON DELETE RESTRICT,
    image_copy_id TEXT NOT NULL,
    enter_operation_id TEXT NOT NULL UNIQUE REFERENCES operations(id) ON DELETE RESTRICT,
    exit_operation_id TEXT UNIQUE REFERENCES operations(id) ON DELETE RESTRICT,
    state TEXT NOT NULL CHECK (state IN (
        'entering', 'active', 'exiting', 'uncertain', 'closed', 'expired', 'failed'
    )),
    original_config_revision_id TEXT NOT NULL,
    original_provider_digest TEXT NOT NULL CHECK (
        length(original_provider_digest) = 71 AND substr(original_provider_digest, 1, 7) = 'sha256:'
    ),
    source_location_id TEXT NOT NULL REFERENCES storage_locations(id) ON DELETE RESTRICT,
    source_object_path TEXT NOT NULL CHECK (source_object_path <> ''),
    source_format TEXT NOT NULL CHECK (source_format IN ('qcow2', 'raw')),
    target_location_id TEXT NOT NULL REFERENCES storage_locations(id) ON DELETE RESTRICT,
    rescue_volume_id TEXT NOT NULL CHECK (rescue_volume_id <> ''),
    rescue_volume_marker TEXT NOT NULL CHECK (rescue_volume_marker <> ''),
    rescue_object_path TEXT NOT NULL CHECK (rescue_object_path <> ''),
    seed_volume_id TEXT NOT NULL CHECK (seed_volume_id <> ''),
    seed_volume_marker TEXT NOT NULL CHECK (seed_volume_marker <> ''),
    seed_object_path TEXT NOT NULL CHECK (seed_object_path <> ''),
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL CHECK (expires_at > created_at),
    activated_at TIMESTAMPTZ,
    closed_at TIMESTAMPTZ,
    active_image_copy_id TEXT GENERATED ALWAYS AS (
        CASE WHEN state NOT IN ('closed', 'expired', 'failed') THEN image_copy_id END
    ) STORED,
    CHECK ((state = 'entering' AND activated_at IS NULL AND closed_at IS NULL AND exit_operation_id IS NULL)
        OR (state IN ('active', 'uncertain') AND activated_at IS NOT NULL AND closed_at IS NULL)
        OR (state = 'exiting' AND activated_at IS NOT NULL AND closed_at IS NULL AND exit_operation_id IS NOT NULL)
        OR (state IN ('closed', 'expired', 'failed') AND closed_at IS NOT NULL)),
    CONSTRAINT fk_rescue_sessions_active_copy
        FOREIGN KEY (active_image_copy_id)
        REFERENCES image_copies(id) ON DELETE RESTRICT,
    FOREIGN KEY (server_id, original_config_revision_id)
        REFERENCES native_config_revisions(server_id, id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX idx_rescue_sessions_current_server
    ON rescue_sessions(server_id)
    WHERE state IN ('entering', 'active', 'exiting', 'uncertain');

CREATE INDEX idx_rescue_sessions_expiry
    ON rescue_sessions(state, expires_at, id);

CREATE INDEX idx_rescue_active_image_copy
    ON rescue_sessions(active_image_copy_id)
    WHERE active_image_copy_id IS NOT NULL;

CREATE TRIGGER rescue_sessions_identity_immutable
BEFORE UPDATE ON rescue_sessions
FOR EACH ROW
WHEN (
    OLD.id <> NEW.id
    OR OLD.server_id <> NEW.server_id
    OR OLD.binding_generation <> NEW.binding_generation
    OR OLD.image_revision_id <> NEW.image_revision_id
    OR OLD.image_copy_id <> NEW.image_copy_id
    OR OLD.enter_operation_id <> NEW.enter_operation_id
    OR OLD.original_config_revision_id <> NEW.original_config_revision_id
    OR OLD.original_provider_digest <> NEW.original_provider_digest
    OR OLD.source_location_id <> NEW.source_location_id
    OR OLD.source_object_path <> NEW.source_object_path
    OR OLD.source_format <> NEW.source_format
    OR OLD.target_location_id <> NEW.target_location_id
    OR OLD.rescue_volume_id <> NEW.rescue_volume_id
    OR OLD.rescue_volume_marker <> NEW.rescue_volume_marker
    OR OLD.rescue_object_path <> NEW.rescue_object_path
    OR OLD.seed_volume_id <> NEW.seed_volume_id
    OR OLD.seed_volume_marker <> NEW.seed_volume_marker
    OR OLD.seed_object_path <> NEW.seed_object_path
    OR OLD.created_at <> NEW.created_at
    OR OLD.expires_at <> NEW.expires_at
)
EXECUTE FUNCTION reject_row_mutation('RescueSession identity is immutable');

-- Provisioning profiles and server configuration
CREATE TABLE provisioning_profiles (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    name TEXT NOT NULL UNIQUE CHECK (name <> ''),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE provisioning_profile_drafts (
    profile_id TEXT PRIMARY KEY REFERENCES provisioning_profiles(id) ON DELETE RESTRICT,
    spec_json JSONB NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    updated_at TIMESTAMPTZ NOT NULL,
    updated_by TEXT NOT NULL CHECK (updated_by <> '')
);

CREATE TABLE provisioning_profile_revisions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    profile_id TEXT NOT NULL REFERENCES provisioning_profiles(id) ON DELETE RESTRICT,
    revision_number BIGINT NOT NULL CHECK (revision_number > 0),
    source_draft_revision BIGINT NOT NULL CHECK (source_draft_revision > 0),
    provider_kind TEXT NOT NULL CHECK (provider_kind IN ('pve', 'native_qemu')),
    server_kind TEXT NOT NULL CHECK (server_kind IN ('pve_qemu', 'pve_lxc', 'native_qemu')),
    image_revision_id TEXT NOT NULL REFERENCES image_revisions(id) ON DELETE RESTRICT,
    storage_pool_id TEXT REFERENCES storage_pools(id) ON DELETE RESTRICT,
    storage_location_id TEXT REFERENCES storage_locations(id) ON DELETE RESTRICT,
    spec_json JSONB NOT NULL,
    published_at TIMESTAMPTZ NOT NULL,
    published_by TEXT NOT NULL CHECK (published_by <> ''),
    UNIQUE (profile_id, revision_number),
    UNIQUE (profile_id, source_draft_revision),
    CHECK (
        (provider_kind = 'pve' AND server_kind IN ('pve_qemu', 'pve_lxc')
            AND storage_pool_id IS NOT NULL AND storage_location_id IS NULL)
        OR (provider_kind = 'native_qemu' AND server_kind = 'native_qemu'
            AND storage_pool_id IS NULL AND storage_location_id IS NOT NULL)
    )
);

CREATE TRIGGER provisioning_profile_revisions_immutable
BEFORE UPDATE OR DELETE ON provisioning_profile_revisions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('provisioning profile revision is immutable');

CREATE TABLE provisioning_profile_revision_networks (
    revision_id TEXT NOT NULL REFERENCES provisioning_profile_revisions(id) ON DELETE RESTRICT,
    network_id TEXT NOT NULL REFERENCES networks(id) ON DELETE RESTRICT,
    ipv4_prefix_id TEXT,
    ipv6_prefix_id TEXT,
    ipv6_delegation_prefix_id TEXT,
    firewall_enabled BOOLEAN NOT NULL,
    rate_policy_json JSONB NOT NULL CHECK (octet_length(rate_policy_json::text) <= 1024),
    position BIGINT NOT NULL CHECK (position >= 0 AND position < 8),
    PRIMARY KEY (revision_id, network_id),
    UNIQUE (revision_id, position),
    CHECK (ipv6_delegation_prefix_id IS NULL OR ipv6_prefix_id IS NOT NULL),
    FOREIGN KEY (ipv4_prefix_id, network_id)
        REFERENCES network_prefix_bindings(prefix_id, network_id) ON DELETE RESTRICT,
    FOREIGN KEY (ipv6_prefix_id, network_id)
        REFERENCES network_prefix_bindings(prefix_id, network_id) ON DELETE RESTRICT,
    FOREIGN KEY (ipv6_delegation_prefix_id, network_id)
        REFERENCES network_prefix_bindings(prefix_id, network_id) ON DELETE RESTRICT
);

CREATE FUNCTION enforce_provisioning_profile_revision_networks_prefix_family() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF (NEW.ipv4_prefix_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM network_prefix_options WHERE id = NEW.ipv4_prefix_id AND network_id = NEW.network_id
            AND family = 4 AND allocation_mode = 'address'
    ))
    OR (NEW.ipv6_prefix_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM network_prefix_options WHERE id = NEW.ipv6_prefix_id AND network_id = NEW.network_id
            AND family = 6 AND allocation_mode = 'address'
    ))
    OR (NEW.ipv6_delegation_prefix_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM network_prefix_options WHERE id = NEW.ipv6_delegation_prefix_id AND network_id = NEW.network_id
            AND family = 6 AND allocation_mode = 'prefix_delegation'
    )) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'provisioning profile prefix family mismatch';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER provisioning_profile_revision_networks_prefix_family
BEFORE INSERT ON provisioning_profile_revision_networks
FOR EACH ROW EXECUTE FUNCTION enforce_provisioning_profile_revision_networks_prefix_family();

CREATE TABLE provisioning_profile_revision_retirements (
    revision_id TEXT PRIMARY KEY REFERENCES provisioning_profile_revisions(id) ON DELETE RESTRICT,
    retired_at TIMESTAMPTZ NOT NULL,
    retired_by TEXT NOT NULL CHECK (retired_by <> ''),
    reason TEXT NOT NULL CHECK (reason <> '')
);

CREATE TRIGGER provisioning_profile_revision_retirements_immutable
BEFORE UPDATE OR DELETE ON provisioning_profile_revision_retirements
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('provisioning profile revision retirement is immutable');

CREATE TABLE server_preallocations (
    server_id TEXT PRIMARY KEY REFERENCES servers(id),
    host_id BIGINT NOT NULL REFERENCES hosts(id),
    plan_revision_id TEXT NOT NULL REFERENCES plan_revisions(id),
    selection_json JSONB NOT NULL,
    storage_pool_id TEXT REFERENCES storage_pools(id),
    storage_location_id TEXT REFERENCES storage_locations(id),
    storage_bytes BIGINT NOT NULL CHECK (storage_bytes > 0),
    reservation_operation_id TEXT NOT NULL UNIQUE REFERENCES operations(id),
    operation_id TEXT REFERENCES operations(id),
    created_at TIMESTAMPTZ NOT NULL,
    CHECK ((storage_pool_id IS NULL) <> (storage_location_id IS NULL)),
    CHECK (operation_id IS DISTINCT FROM reservation_operation_id)
);

CREATE TABLE native_hardware_changes (
    id TEXT PRIMARY KEY REFERENCES operations(id),
    server_id TEXT NOT NULL REFERENCES servers(id),
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    change_key TEXT NOT NULL,
    vcpus BIGINT NOT NULL CHECK (vcpus >= 0),
    memory_bytes BIGINT NOT NULL CHECK (memory_bytes >= 0),
    storage_bytes BIGINT NOT NULL CHECK (storage_bytes >= 0),
    nics BIGINT NOT NULL CHECK (nics >= 0),
    created_at TIMESTAMPTZ NOT NULL,
    superseded_at TIMESTAMPTZ,
    applied_at TIMESTAMPTZ,
    application_id TEXT REFERENCES operations(id),
    image_copy_id TEXT REFERENCES image_copies(id),
    target_json JSONB NOT NULL DEFAULT '{}'
);

CREATE INDEX native_hardware_changes_media_copy
    ON native_hardware_changes(image_copy_id)
    WHERE image_copy_id IS NOT NULL;

CREATE UNIQUE INDEX native_hardware_changes_pending_key
    ON native_hardware_changes(server_id, change_key)
    WHERE superseded_at IS NULL AND applied_at IS NULL;

CREATE TABLE native_hardware_applications (
    operation_id TEXT PRIMARY KEY REFERENCES operations(id),
    server_id TEXT NOT NULL REFERENCES servers(id),
    phase TEXT NOT NULL CHECK (phase IN ('stopping', 'applying', 'starting', 'reinstalling', 'finished'))
);

CREATE TABLE native_hardware_steps (
    operation_id TEXT PRIMARY KEY REFERENCES operations(id),
    application_id TEXT NOT NULL REFERENCES native_hardware_applications(operation_id),
    change_id TEXT REFERENCES native_hardware_changes(id)
);

CREATE INDEX native_hardware_steps_application
    ON native_hardware_steps(application_id);

-- Transfers and migration
CREATE TABLE data_transfers (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    purpose TEXT NOT NULL CHECK (purpose IN ('image_import', 'backup_read', 'backup_write', 'cold_migration')),
    source_kind TEXT NOT NULL CHECK (source_kind IN ('host', 'catalog', 'backup_repository_revision')),
    source_id TEXT NOT NULL CHECK (source_id <> ''),
    destination_kind TEXT NOT NULL
        CHECK (destination_kind IN ('host', 'catalog', 'backup_repository_revision')),
    destination_id TEXT NOT NULL CHECK (destination_id <> ''),
    object_id TEXT NOT NULL CHECK (object_id <> ''),
    size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
    digest TEXT NOT NULL DEFAULT '' CHECK (digest = '' OR (digest LIKE 'sha256:%' AND length(digest) = 71)),
    chunk_size BIGINT NOT NULL CHECK (chunk_size > 0),
    committed_offset BIGINT NOT NULL CHECK (committed_offset >= 0),
    source_fingerprint TEXT NOT NULL DEFAULT '',
    destination_fingerprint TEXT NOT NULL DEFAULT '',
    authorization_digest TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL
        CHECK (state IN (
            'pending', 'authorized', 'transferring', 'verifying',
            'succeeded', 'failed', 'uncertain', 'expired'
        )),
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL CHECK (expires_at > created_at),
    finished_at TIMESTAMPTZ,
    CHECK (source_kind <> destination_kind OR source_id <> destination_id),
    CHECK (committed_offset <= size_bytes),
    CHECK (
        (purpose = 'image_import' AND (
            (size_bytes = 0 AND committed_offset = 0)
            OR (size_bytes > 0 AND digest <> '')
        ))
        OR (purpose <> 'image_import' AND size_bytes > 0 AND digest <> '')
    ),
    CHECK (state IN ('failed', 'expired') OR
        (state = 'pending') = (source_fingerprint = '' AND destination_fingerprint = '' AND authorization_digest = '')),
    CHECK (
        (state IN ('succeeded', 'failed', 'expired') AND finished_at IS NOT NULL)
        OR (state NOT IN ('succeeded', 'failed', 'expired') AND finished_at IS NULL)
    )
);

CREATE INDEX idx_data_transfers_operation
    ON data_transfers(operation_id, state);

CREATE TRIGGER data_transfers_transition
BEFORE UPDATE ON data_transfers
FOR EACH ROW
WHEN (
    OLD.id <> NEW.id
    OR OLD.operation_id <> NEW.operation_id
    OR OLD.purpose <> NEW.purpose
    OR OLD.source_kind <> NEW.source_kind
    OR OLD.source_id <> NEW.source_id
    OR OLD.destination_kind <> NEW.destination_kind
    OR OLD.destination_id <> NEW.destination_id
    OR OLD.object_id <> NEW.object_id
    OR ((OLD.size_bytes <> NEW.size_bytes OR OLD.digest <> NEW.digest) AND NOT (
        OLD.purpose = 'image_import'
        AND OLD.size_bytes = 0
        AND NEW.size_bytes > 0
        AND (OLD.digest = '' OR OLD.digest = NEW.digest)
        AND NEW.digest LIKE 'sha256:%'
        AND length(NEW.digest) = 71
        AND OLD.committed_offset = 0
        AND NEW.committed_offset = NEW.size_bytes
        AND OLD.state IN ('transferring', 'uncertain')
        AND NEW.state = OLD.state
    ))
    OR OLD.chunk_size <> NEW.chunk_size
    OR OLD.created_at <> NEW.created_at
    OR OLD.expires_at <> NEW.expires_at
    OR NEW.committed_offset < OLD.committed_offset
    OR (OLD.state <> 'pending' AND (
        OLD.source_fingerprint <> NEW.source_fingerprint
        OR OLD.destination_fingerprint <> NEW.destination_fingerprint
        OR OLD.authorization_digest <> NEW.authorization_digest
    ))
    OR OLD.state IN ('succeeded', 'failed', 'expired')
    OR (OLD.state = 'pending' AND NEW.state NOT IN ('pending', 'authorized', 'failed', 'expired'))
    OR (OLD.state = 'authorized' AND NEW.state NOT IN ('authorized', 'transferring', 'failed', 'expired'))
    OR (OLD.state = 'transferring' AND NEW.state NOT IN ('transferring', 'verifying', 'failed', 'uncertain', 'expired'))
    OR (OLD.state = 'verifying' AND NEW.state NOT IN ('verifying', 'succeeded', 'failed', 'uncertain'))
    OR (OLD.state = 'uncertain' AND NEW.state NOT IN ('uncertain', 'succeeded', 'failed', 'expired'))
)
EXECUTE FUNCTION reject_row_mutation('invalid data transfer transition');

CREATE TABLE data_transfer_cleanups (
    transfer_id TEXT PRIMARY KEY REFERENCES data_transfers(id) ON DELETE CASCADE,
    source_done BOOLEAN NOT NULL DEFAULT FALSE,
    destination_done BOOLEAN NOT NULL DEFAULT FALSE,
    attempts BIGINT NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL,
    last_error_code TEXT NOT NULL DEFAULT '' CHECK (length(last_error_code) <= 128),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_data_transfer_cleanups_due
    ON data_transfer_cleanups(next_attempt_at, transfer_id);

CREATE TABLE native_migrations (
    operation_id TEXT PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    source_host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    destination_host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    current_generation BIGINT NOT NULL CHECK (current_generation > 0),
    destination_generation BIGINT NOT NULL CHECK (destination_generation = current_generation + 1),
    current_target_json JSONB NOT NULL CHECK (octet_length(current_target_json::text) <= 4096),
    destination_target_json JSONB NOT NULL CHECK (octet_length(destination_target_json::text) <= 4096),
    volumes_json JSONB NOT NULL CHECK (octet_length(volumes_json::text) <= 1048576),
    nics_json JSONB NOT NULL CHECK (octet_length(nics_json::text) <= 65536),
    media_json JSONB NOT NULL CHECK (octet_length(media_json::text) <= 65536),
    destination_policy_json JSONB NOT NULL DEFAULT 'null' CHECK (
        destination_policy_json = 'null'::jsonb OR octet_length(destination_policy_json::text) <= 8388608
    ),
    source_result_json JSONB NOT NULL DEFAULT 'null' CHECK (
        source_result_json = 'null'::jsonb OR octet_length(source_result_json::text) <= 1048576
    ),
    destination_result_json JSONB NOT NULL DEFAULT 'null' CHECK (
        destination_result_json = 'null'::jsonb OR octet_length(destination_result_json::text) <= 1048576
    ),
    source_operation_id TEXT NOT NULL UNIQUE CHECK (source_operation_id <> ''),
    destination_prepare_operation_id TEXT NOT NULL UNIQUE CHECK (destination_prepare_operation_id <> ''),
    destination_activate_operation_id TEXT NOT NULL UNIQUE CHECK (destination_activate_operation_id <> ''),
    destination_cleanup_operation_id TEXT NOT NULL UNIQUE CHECK (destination_cleanup_operation_id <> ''),
    active_transfer_id TEXT REFERENCES data_transfers(id) ON DELETE RESTRICT,
    transfer_index BIGINT NOT NULL DEFAULT 0 CHECK (transfer_index >= 0),
    destination_revision TEXT NOT NULL DEFAULT '',
    phase TEXT NOT NULL CHECK (phase IN (
        'reserved', 'source_preparing', 'source_stopped',
        'destination_preparing', 'destination_staged', 'transferring',
        'destination_activating', 'destination_ready', 'binding_switched',
        'source_retained', 'succeeded', 'resolved', 'uncertain'
    )),
    outcome TEXT NOT NULL CHECK (outcome IN (
        'source_current', 'destination_staged', 'destination_running', 'uncertain'
    )),
    error_code TEXT NOT NULL DEFAULT '' CHECK (length(error_code) <= 128),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK (source_host_id <> destination_host_id),
    CHECK (
        (source_result_json = 'null'::jsonb AND phase IN ('reserved', 'source_preparing', 'resolved', 'uncertain'))
        OR (source_result_json <> 'null'::jsonb AND phase NOT IN ('reserved', 'source_preparing'))
    ),
    CHECK (phase <> 'succeeded' OR outcome IN ('destination_staged', 'destination_running')),
    CHECK (phase <> 'uncertain' OR error_code <> '')
);

CREATE INDEX idx_native_migrations_phase
    ON native_migrations(phase, updated_at, operation_id);

CREATE TRIGGER native_migrations_transition
BEFORE UPDATE ON native_migrations
FOR EACH ROW
WHEN (
    OLD.operation_id <> NEW.operation_id
    OR OLD.source_host_id <> NEW.source_host_id
    OR OLD.destination_host_id <> NEW.destination_host_id
    OR OLD.current_generation <> NEW.current_generation
    OR OLD.destination_generation <> NEW.destination_generation
    OR OLD.current_target_json <> NEW.current_target_json
    OR OLD.destination_target_json <> NEW.destination_target_json
    OR OLD.volumes_json <> NEW.volumes_json AND OLD.source_result_json <> 'null'::jsonb
    OR OLD.nics_json <> NEW.nics_json
    OR OLD.media_json <> NEW.media_json
    OR OLD.destination_policy_json <> 'null'::jsonb AND OLD.destination_policy_json <> NEW.destination_policy_json
    OR OLD.source_operation_id <> NEW.source_operation_id
    OR OLD.destination_prepare_operation_id <> NEW.destination_prepare_operation_id
    OR OLD.destination_activate_operation_id <> NEW.destination_activate_operation_id
    OR OLD.destination_cleanup_operation_id <> NEW.destination_cleanup_operation_id
    OR OLD.created_at <> NEW.created_at
    OR NEW.transfer_index < OLD.transfer_index
    OR NOT CASE OLD.phase
        WHEN 'reserved'               THEN NEW.phase IN ('reserved', 'source_preparing', 'uncertain')
        WHEN 'source_preparing'       THEN NEW.phase IN ('source_preparing', 'source_stopped', 'uncertain')
        WHEN 'source_stopped'         THEN NEW.phase IN ('source_stopped', 'destination_preparing', 'uncertain')
        WHEN 'destination_preparing'  THEN NEW.phase IN ('destination_preparing', 'destination_staged', 'uncertain')
        WHEN 'destination_staged'     THEN NEW.phase IN (
            'destination_staged', 'transferring', 'destination_activating', 'uncertain'
        )
        WHEN 'transferring'           THEN NEW.phase IN (
            'transferring', 'destination_staged', 'destination_activating', 'uncertain'
        )
        WHEN 'destination_activating' THEN NEW.phase IN ('destination_activating', 'destination_ready', 'uncertain')
        WHEN 'destination_ready'      THEN NEW.phase IN ('destination_ready', 'binding_switched', 'uncertain')
        WHEN 'binding_switched'       THEN NEW.phase IN ('binding_switched', 'source_retained', 'uncertain')
        WHEN 'source_retained'        THEN NEW.phase IN ('source_retained', 'succeeded')
        WHEN 'uncertain'              THEN NEW.phase IN (
            'uncertain', 'source_preparing', 'destination_preparing', 'destination_staged',
            'transferring', 'destination_activating', 'destination_ready', 'binding_switched',
            'source_retained', 'resolved'
        )
        ELSE FALSE
    END
)
EXECUTE FUNCTION reject_row_mutation('invalid Native migration transition');

CREATE TABLE cross_provider_migrations (
    operation_id TEXT PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    source_provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    destination_provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    source_host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    destination_host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    current_generation BIGINT NOT NULL CHECK (current_generation > 0),
    destination_generation BIGINT NOT NULL CHECK (destination_generation = current_generation + 1),
    current_target_json JSONB NOT NULL CHECK (octet_length(current_target_json::text) <= 4096),
    destination_target_json JSONB NOT NULL DEFAULT 'null' CHECK (
        destination_target_json = 'null'::jsonb OR octet_length(destination_target_json::text) <= 4096
    ),
    os_json JSONB NOT NULL CHECK (octet_length(os_json::text) <= 65536),
    native_source_config_json JSONB NOT NULL DEFAULT 'null' CHECK (
        native_source_config_json = 'null'::jsonb OR octet_length(native_source_config_json::text) <= 1048576
    ),
    disks_json JSONB NOT NULL
        CHECK (jsonb_typeof(disks_json) = 'array' AND octet_length(disks_json::text) <= 1048576),
    nvram_json JSONB NOT NULL DEFAULT 'null' CHECK (
        nvram_json = 'null'::jsonb OR octet_length(nvram_json::text) <= 65536
    ),
    native_destination_json JSONB NOT NULL DEFAULT 'null' CHECK (
        native_destination_json = 'null'::jsonb OR octet_length(native_destination_json::text) <= 8388608
    ),
    pve_destination_json JSONB NOT NULL DEFAULT 'null' CHECK (
        pve_destination_json = 'null'::jsonb OR octet_length(pve_destination_json::text) <= 1048576
    ),
    destination_native_config_json JSONB NOT NULL DEFAULT 'null' CHECK (
        destination_native_config_json = 'null'::jsonb OR octet_length(destination_native_config_json::text) <= 1048576
    ),
    source_native_volumes_json JSONB NOT NULL DEFAULT '[]' CHECK (
        jsonb_typeof(source_native_volumes_json) = 'array' AND octet_length(source_native_volumes_json::text) <= 1048576
    ),
    source_result_json JSONB NOT NULL DEFAULT 'null' CHECK (
        source_result_json = 'null'::jsonb OR octet_length(source_result_json::text) <= 1048576
    ),
    destination_result_json JSONB NOT NULL DEFAULT 'null' CHECK (
        destination_result_json = 'null'::jsonb OR octet_length(destination_result_json::text) <= 1048576
    ),
    source_operation_id TEXT NOT NULL UNIQUE CHECK (source_operation_id <> ''),
    destination_prepare_operation_id TEXT NOT NULL UNIQUE CHECK (destination_prepare_operation_id <> ''),
    destination_activate_operation_id TEXT NOT NULL UNIQUE CHECK (destination_activate_operation_id <> ''),
    active_transfer_id TEXT REFERENCES data_transfers(id) ON DELETE RESTRICT,
    transfer_index BIGINT NOT NULL DEFAULT 0 CHECK (transfer_index >= 0),
    destination_revision TEXT NOT NULL DEFAULT '',
    preserve_ip BOOLEAN NOT NULL DEFAULT FALSE,
    phase TEXT NOT NULL CHECK (phase IN (
        'reserved', 'source_preparing', 'source_stopped',
        'destination_preparing', 'destination_staged', 'transferring',
        'destination_activating', 'destination_ready', 'binding_switched',
        'meter_starting', 'source_retained', 'succeeded', 'resolved', 'uncertain'
    )),
    outcome TEXT NOT NULL CHECK (outcome IN (
        'source_current', 'destination_staged', 'destination_running', 'uncertain'
    )),
    error_code TEXT NOT NULL DEFAULT '' CHECK (length(error_code) <= 128),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK (source_provider_id <> destination_provider_id),
    CHECK (source_host_id <> destination_host_id),
    CHECK ((native_destination_json = 'null'::jsonb) <> (pve_destination_json = 'null'::jsonb)),
    CHECK ((source_result_json = 'null'::jsonb AND phase IN ('reserved', 'source_preparing', 'resolved', 'uncertain'))
        OR (source_result_json <> 'null'::jsonb AND phase NOT IN ('reserved', 'source_preparing'))),
    CHECK (phase NOT IN ('destination_ready', 'binding_switched', 'meter_starting', 'source_retained', 'succeeded')
        OR destination_result_json <> 'null'::jsonb),
    CHECK (phase <> 'succeeded' OR outcome IN ('destination_staged', 'destination_running')),
    CHECK (phase <> 'uncertain' OR error_code <> '')
);

CREATE INDEX idx_cross_provider_migrations_phase
    ON cross_provider_migrations(phase, updated_at, operation_id);

CREATE TRIGGER cross_provider_migrations_transition
BEFORE UPDATE ON cross_provider_migrations
FOR EACH ROW
WHEN (
    OLD.operation_id <> NEW.operation_id
    OR OLD.source_provider_id <> NEW.source_provider_id
    OR OLD.destination_provider_id <> NEW.destination_provider_id
    OR OLD.source_host_id <> NEW.source_host_id
    OR OLD.destination_host_id <> NEW.destination_host_id
    OR OLD.current_generation <> NEW.current_generation
    OR OLD.destination_generation <> NEW.destination_generation
    OR OLD.current_target_json <> NEW.current_target_json
    OR (OLD.destination_target_json <> 'null'::jsonb
        AND OLD.destination_target_json <> NEW.destination_target_json)
    OR OLD.os_json <> NEW.os_json
    OR OLD.native_source_config_json <> NEW.native_source_config_json
    OR OLD.disks_json <> NEW.disks_json
    OR OLD.nvram_json <> NEW.nvram_json
    OR (OLD.native_destination_json -> 'native_policy' IS NOT NULL
        AND OLD.native_destination_json <> NEW.native_destination_json)
    OR OLD.pve_destination_json <> (CASE
        WHEN OLD.pve_destination_json -> 'isolation' IS NULL
            AND jsonb_typeof(NEW.pve_destination_json) = 'object'
        THEN NEW.pve_destination_json - 'isolation'
        ELSE NEW.pve_destination_json END)
    OR (OLD.destination_native_config_json <> 'null'::jsonb
        AND OLD.destination_native_config_json <> NEW.destination_native_config_json)
    OR OLD.source_native_volumes_json <> NEW.source_native_volumes_json
    OR (OLD.source_result_json <> 'null'::jsonb
        AND OLD.source_result_json <> NEW.source_result_json)
    OR (OLD.destination_result_json <> 'null'::jsonb
        AND OLD.destination_result_json <> NEW.destination_result_json)
    OR (OLD.destination_revision <> ''
        AND OLD.destination_revision <> NEW.destination_revision)
    OR OLD.source_operation_id <> NEW.source_operation_id
    OR OLD.destination_prepare_operation_id <> NEW.destination_prepare_operation_id
    OR OLD.destination_activate_operation_id <> NEW.destination_activate_operation_id
    OR OLD.preserve_ip <> NEW.preserve_ip
    OR OLD.created_at <> NEW.created_at
    OR NEW.transfer_index < OLD.transfer_index
    OR NOT CASE OLD.phase
        WHEN 'reserved'               THEN NEW.phase IN ('reserved', 'source_preparing', 'resolved', 'uncertain')
        WHEN 'source_preparing'       THEN NEW.phase IN ('source_preparing', 'source_stopped', 'uncertain')
        WHEN 'source_stopped'         THEN NEW.phase IN ('source_stopped', 'destination_preparing', 'uncertain')
        WHEN 'destination_preparing'  THEN NEW.phase IN ('destination_preparing', 'destination_staged', 'uncertain')
        WHEN 'destination_staged'     THEN NEW.phase IN (
            'destination_staged', 'transferring', 'destination_activating', 'uncertain'
        )
        WHEN 'transferring'           THEN NEW.phase IN (
            'transferring', 'destination_staged', 'destination_activating', 'uncertain'
        )
        WHEN 'destination_activating' THEN NEW.phase IN ('destination_activating', 'destination_ready', 'uncertain')
        WHEN 'destination_ready'      THEN NEW.phase IN ('destination_ready', 'binding_switched', 'uncertain')
        WHEN 'binding_switched'       THEN NEW.phase IN ('binding_switched', 'meter_starting', 'uncertain')
        WHEN 'meter_starting'         THEN NEW.phase IN ('meter_starting', 'source_retained', 'uncertain')
        WHEN 'source_retained'        THEN NEW.phase IN ('source_retained', 'succeeded')
        WHEN 'uncertain'              THEN NEW.phase IN (
            'uncertain', 'destination_ready', 'binding_switched', 'meter_starting', 'source_retained',
            'resolved'
        )
        ELSE FALSE
    END
)
EXECUTE FUNCTION reject_row_mutation('invalid cross-Provider migration transition');

CREATE TABLE migration_artifact_cleanups (
    operation_id TEXT PRIMARY KEY REFERENCES cross_provider_migrations(operation_id) ON DELETE CASCADE,
    attempts BIGINT NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL,
    last_error_code TEXT NOT NULL DEFAULT '' CHECK (length(last_error_code) <= 128),
    completed_at TIMESTAMPTZ
);

CREATE INDEX idx_migration_artifact_cleanups_due
    ON migration_artifact_cleanups(next_attempt_at, operation_id)
    WHERE completed_at IS NULL;

CREATE TABLE cross_provider_migration_nics (
    operation_id TEXT NOT NULL REFERENCES cross_provider_migrations(operation_id) ON DELETE RESTRICT,
    nic_id TEXT NOT NULL REFERENCES server_nics(id) ON DELETE RESTRICT,
    source_network_id TEXT NOT NULL REFERENCES networks(id) ON DELETE RESTRICT,
    destination_network_id TEXT NOT NULL REFERENCES networks(id) ON DELETE RESTRICT,
    PRIMARY KEY (operation_id, nic_id),
    CHECK (source_network_id <> destination_network_id)
);

CREATE TABLE pve_migration_network_changes (
    operation_id TEXT PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    requests_json JSONB NOT NULL CHECK (jsonb_typeof(requests_json) = 'array')
);

CREATE TABLE live_migration_sessions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    operation_id TEXT NOT NULL UNIQUE REFERENCES operations(id) ON DELETE RESTRICT,
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    source_host_id BIGINT NOT NULL,
    destination_host_id BIGINT NOT NULL,
    source_generation BIGINT NOT NULL CHECK (source_generation > 0),
    destination_generation BIGINT NOT NULL CHECK (destination_generation = source_generation + 1),
    incarnation_id TEXT NOT NULL CHECK (incarnation_id <> ''),
    domain_uuid TEXT NOT NULL CHECK (domain_uuid <> ''),
    mode TEXT NOT NULL CHECK (mode = 'hybrid'),
    expected_revision TEXT NOT NULL CHECK (
        length(expected_revision) = 71 AND substr(expected_revision, 1, 7) = 'sha256:'
    ),
    abi_digest TEXT NOT NULL CHECK (
        length(abi_digest) = 71 AND substr(abi_digest, 1, 7) = 'sha256:'
    ),
    plan_json JSONB NOT NULL CHECK (octet_length(plan_json::text) <= 8388608),
    media_plan_json JSONB NOT NULL CHECK (
        jsonb_typeof(media_plan_json) = 'array'
        AND octet_length(media_plan_json::text) <= 1048576
    ),
    authorization_digest TEXT NOT NULL DEFAULT '' CHECK (
        authorization_digest = '' OR
        length(authorization_digest) = 71 AND substr(authorization_digest, 1, 7) = 'sha256:'
    ),
    state TEXT NOT NULL CHECK (state IN (
        'reserved', 'source_beginning', 'source_ready', 'destination_preparing',
        'destination_ready', 'source_migrating', 'destination_finishing',
        'destination_paused', 'source_meter_closing', 'source_confirming',
        'source_confirmed', 'policy_applying', 'binding_switching',
        'meter_starting', 'destination_resuming',
        'source_retained', 'succeeded', 'failed',
        'uncertain', 'resolved'
    )),
    outcome TEXT NOT NULL CHECK (outcome IN (
        'source_current', 'destination_paused', 'destination_stopped', 'destination_running', 'uncertain'
    )),
    error_code TEXT NOT NULL DEFAULT '' CHECK (length(error_code) <= 128),
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL CHECK (expires_at > created_at),
    updated_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ,
    CHECK (source_host_id <> destination_host_id),
    CHECK (
        (state IN ('succeeded', 'failed', 'resolved') AND finished_at IS NOT NULL)
        OR (state NOT IN ('succeeded', 'failed', 'resolved') AND finished_at IS NULL)
    ),
    CHECK ((state IN ('uncertain', 'failed', 'resolved')) = (error_code <> '')),
    CHECK (state <> 'succeeded' OR outcome IN ('destination_paused', 'destination_stopped', 'destination_running')),
    CHECK (state <> 'destination_paused' OR outcome = 'destination_paused'),
    CHECK (state <> 'source_retained' OR outcome IN ('destination_paused', 'destination_stopped', 'destination_running')),
    FOREIGN KEY (source_host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT,
    FOREIGN KEY (destination_host_id) REFERENCES hosts(id) ON DELETE RESTRICT,
    FOREIGN KEY (server_id, source_generation)
        REFERENCES server_bindings(server_id, generation) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX idx_live_migration_sessions_active_server
    ON live_migration_sessions(server_id)
    WHERE state NOT IN ('succeeded', 'failed', 'resolved');

CREATE INDEX idx_live_migration_sessions_state
    ON live_migration_sessions(state, updated_at, id);

CREATE FUNCTION enforce_live_migration_sessions_require_native() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM operations operation
        JOIN servers server ON server.id = NEW.server_id
        JOIN providers provider ON provider.id = NEW.provider_id
        JOIN server_bindings binding
          ON binding.server_id = NEW.server_id AND binding.generation = NEW.source_generation
        WHERE operation.id = NEW.operation_id AND operation.type = 'server.migrate'
          AND server.kind = 'native_qemu' AND provider.kind = 'native_qemu'
          AND binding.provider_id = NEW.provider_id AND binding.host_id = NEW.source_host_id
          AND binding.incarnation_id = NEW.incarnation_id
          AND binding.native_domain_uuid = NEW.domain_uuid AND binding.unbound_at IS NULL
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'LiveMigrationSession requires the current Native Binding';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER live_migration_sessions_require_native
BEFORE INSERT ON live_migration_sessions
FOR EACH ROW EXECUTE FUNCTION enforce_live_migration_sessions_require_native();

CREATE TRIGGER live_migration_sessions_transition
BEFORE UPDATE ON live_migration_sessions
FOR EACH ROW
WHEN (
    OLD.id <> NEW.id
    OR OLD.operation_id <> NEW.operation_id
    OR OLD.server_id <> NEW.server_id
    OR OLD.provider_id <> NEW.provider_id
    OR OLD.source_host_id <> NEW.source_host_id
    OR OLD.destination_host_id <> NEW.destination_host_id
    OR OLD.source_generation <> NEW.source_generation
    OR OLD.destination_generation <> NEW.destination_generation
    OR OLD.incarnation_id <> NEW.incarnation_id
    OR OLD.domain_uuid <> NEW.domain_uuid
    OR OLD.mode <> NEW.mode
    OR OLD.expected_revision <> NEW.expected_revision
    OR OLD.abi_digest <> NEW.abi_digest
    OR OLD.plan_json <> NEW.plan_json
    OR OLD.media_plan_json <> NEW.media_plan_json
    OR OLD.created_at <> NEW.created_at
    OR OLD.expires_at <> NEW.expires_at
    OR NEW.updated_at < OLD.updated_at
    OR (OLD.authorization_digest <> '' AND OLD.authorization_digest <> NEW.authorization_digest)
    OR NOT CASE OLD.state
        WHEN 'reserved'              THEN NEW.state IN ('reserved', 'source_beginning', 'failed', 'uncertain')
        WHEN 'source_beginning'      THEN NEW.state IN ('source_beginning', 'source_ready', 'failed', 'uncertain')
        WHEN 'source_ready'          THEN NEW.state IN (
            'source_ready', 'destination_preparing', 'failed', 'uncertain'
        )
        WHEN 'destination_preparing' THEN NEW.state IN (
            'destination_preparing', 'destination_ready', 'failed', 'uncertain'
        )
        WHEN 'destination_ready'     THEN NEW.state IN (
            'destination_ready', 'source_migrating', 'failed', 'uncertain'
        )
        WHEN 'source_migrating'      THEN NEW.state IN (
            'source_migrating', 'destination_finishing', 'failed', 'uncertain'
        )
        WHEN 'destination_finishing' THEN NEW.state IN (
            'destination_finishing', 'destination_paused', 'failed', 'uncertain'
        )
        WHEN 'destination_paused'    THEN NEW.state IN (
            'destination_paused', 'source_meter_closing', 'failed', 'uncertain'
        )
        WHEN 'source_meter_closing'  THEN NEW.state IN ('source_meter_closing', 'source_confirming', 'uncertain')
        WHEN 'source_confirming'     THEN NEW.state IN ('source_confirming', 'source_confirmed', 'uncertain')
        WHEN 'source_confirmed'      THEN NEW.state IN ('source_confirmed', 'policy_applying', 'uncertain')
        WHEN 'policy_applying'       THEN NEW.state IN (
            'policy_applying', 'binding_switching', 'meter_starting', 'uncertain'
        )
        WHEN 'binding_switching'     THEN NEW.state IN ('binding_switching', 'meter_starting', 'uncertain')
        WHEN 'meter_starting'        THEN NEW.state IN ('meter_starting', 'destination_resuming', 'uncertain')
        WHEN 'destination_resuming'  THEN NEW.state IN ('destination_resuming', 'source_retained', 'uncertain')
        WHEN 'source_retained'       THEN NEW.state IN ('source_retained', 'succeeded')
        WHEN 'uncertain'             THEN NEW.state IN ('uncertain', 'policy_applying', 'resolved')
        ELSE FALSE
    END
)
EXECUTE FUNCTION reject_row_mutation('invalid LiveMigrationSession transition');

CREATE TRIGGER live_migration_sessions_immutable_delete
BEFORE DELETE ON live_migration_sessions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('LiveMigrationSession history is immutable');

CREATE TABLE live_migration_resolution_policies (
    resolution_operation_id TEXT PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    parent_operation_id TEXT NOT NULL REFERENCES live_migration_sessions(operation_id) ON DELETE RESTRICT,
    request_json JSONB NOT NULL CHECK (octet_length(request_json::text) <= 8388608),
    created_at TIMESTAMPTZ NOT NULL
);

CREATE TRIGGER live_migration_resolution_policies_immutable
BEFORE UPDATE OR DELETE ON live_migration_resolution_policies
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Live migration resolution policy is immutable');

CREATE TABLE live_migration_resolution_cleanups (
    resolution_operation_id TEXT PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    parent_operation_id TEXT NOT NULL REFERENCES live_migration_sessions(operation_id) ON DELETE RESTRICT,
    request_json JSONB NOT NULL CHECK (octet_length(request_json::text) <= 8388608),
    created_at TIMESTAMPTZ NOT NULL
);

CREATE TRIGGER live_migration_resolution_cleanups_immutable
BEFORE UPDATE OR DELETE ON live_migration_resolution_cleanups
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Live migration resolution cleanup is immutable');

CREATE TABLE live_migration_volume_targets (
    session_id TEXT NOT NULL REFERENCES live_migration_sessions(id) ON DELETE RESTRICT,
    volume_id TEXT NOT NULL REFERENCES volumes(id) ON DELETE RESTRICT,
    source_location_id TEXT NOT NULL REFERENCES storage_locations(id) ON DELETE RESTRICT,
    source_object_path TEXT NOT NULL CHECK (source_object_path <> ''),
    destination_location_id TEXT NOT NULL REFERENCES storage_locations(id) ON DELETE RESTRICT,
    destination_object_path TEXT NOT NULL CHECK (destination_object_path <> ''),
    role TEXT NOT NULL CHECK (role IN ('system', 'data', 'cloud_init')),
    device_index BIGINT NOT NULL CHECK (device_index BETWEEN 0 AND 32),
    format TEXT NOT NULL CHECK (format IN ('qcow2', 'raw')),
    size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
    PRIMARY KEY (session_id, volume_id),
    CHECK (source_location_id <> destination_location_id),
    CHECK (source_object_path = destination_object_path)
);

CREATE INDEX idx_live_migration_volume_targets_destination
    ON live_migration_volume_targets(destination_location_id, destination_object_path);

CREATE TRIGGER live_migration_volume_targets_immutable
BEFORE UPDATE OR DELETE ON live_migration_volume_targets
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Live migration Volume target is immutable');

CREATE TABLE migration_retentions (
    migration_operation_id TEXT PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    server_id TEXT NOT NULL UNIQUE REFERENCES servers(id) ON DELETE RESTRICT,
    kind TEXT NOT NULL CHECK (kind IN ('native_cold', 'cross_provider', 'native_hybrid')),
    source_host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    auto_start TEXT NOT NULL CHECK (auto_start IN ('succeeded', 'failed')),
    state TEXT NOT NULL CHECK (state IN ('retained', 'cleaning')),
    cleanup_operation_id TEXT UNIQUE REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    CHECK ((state = 'cleaning') = (cleanup_operation_id IS NOT NULL))
);

CREATE TABLE migration_source_recoveries (
    resolution_operation_id TEXT PRIMARY KEY REFERENCES operations(id) ON DELETE RESTRICT,
    parent_operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    request_json JSONB NOT NULL
        CHECK (jsonb_typeof(request_json) = 'object' AND octet_length(request_json::text) <= 8388608),
    created_at TIMESTAMPTZ NOT NULL
);

CREATE TRIGGER migration_source_recoveries_immutable
BEFORE UPDATE OR DELETE ON migration_source_recoveries
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('migration source recovery is immutable');

-- Backup repositories and lineage
CREATE TABLE object_endpoints (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    name TEXT NOT NULL UNIQUE CHECK (name <> '' AND length(name) <= 96),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'disabled', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE object_endpoint_revisions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    endpoint_id TEXT NOT NULL REFERENCES object_endpoints(id) ON DELETE RESTRICT,
    revision_number BIGINT NOT NULL CHECK (revision_number > 0),
    driver TEXT NOT NULL CHECK (driver IN (
        'local_mount', 'https_webdav', 'sftp', 'ftps', 's3_compatible', 'rsync_ssh'
    )),
    spec_json JSONB NOT NULL CHECK (octet_length(spec_json::text) <= 65536),
    credential_kind TEXT NOT NULL CHECK (credential_kind IN (
        'none', 'username_password', 'ssh_private_key', 's3_access_key'
    )),
    credential_ciphertext BYTEA NOT NULL DEFAULT decode('', 'hex'),
    cipher_version BIGINT NOT NULL DEFAULT 0 CHECK (cipher_version >= 0),
    key_version BIGINT NOT NULL DEFAULT 0 CHECK (key_version >= 0),
    published_at TIMESTAMPTZ NOT NULL,
    published_by TEXT NOT NULL CHECK (published_by <> ''),
    UNIQUE (endpoint_id, revision_number),
    UNIQUE (id, endpoint_id),
    CHECK ((credential_kind = 'none') = (octet_length(credential_ciphertext) = 0)),
    CHECK ((octet_length(credential_ciphertext) = 0) = (cipher_version = 0 AND key_version = 0))
);

CREATE FUNCTION enforce_object_endpoint_revisions_rotation_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT (
        OLD.id = NEW.id
        AND OLD.endpoint_id = NEW.endpoint_id
        AND OLD.revision_number = NEW.revision_number
        AND OLD.driver = NEW.driver
        AND OLD.spec_json = NEW.spec_json
        AND OLD.credential_kind = NEW.credential_kind
        AND OLD.published_at = NEW.published_at
        AND OLD.published_by = NEW.published_by
        AND OLD.key_version <> NEW.key_version
        AND EXISTS (
            SELECT 1 FROM credential_key_rotations rotation
            WHERE rotation.outcome = 'pending' AND rotation.phase = 'staged'
              AND rotation.target_version = NEW.key_version
        )
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'ObjectEndpointRevision is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER object_endpoint_revisions_rotation_only
BEFORE UPDATE ON object_endpoint_revisions
FOR EACH ROW EXECUTE FUNCTION enforce_object_endpoint_revisions_rotation_only();

CREATE TRIGGER object_endpoint_revisions_immutable_delete
BEFORE DELETE ON object_endpoint_revisions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('ObjectEndpointRevision is immutable');

CREATE TABLE backup_repositories (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    name TEXT NOT NULL CHECK (name <> ''),
    lifecycle TEXT NOT NULL CHECK (lifecycle IN ('active', 'disabled', 'retired')),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (name)
);

CREATE TABLE backup_repository_revisions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    repository_id TEXT NOT NULL REFERENCES backup_repositories(id) ON DELETE RESTRICT,
    revision_number BIGINT NOT NULL CHECK (revision_number > 0),
    driver TEXT NOT NULL CHECK (driver IN ('provider_storage', 'object', 'pbs')),
    spec_json JSONB NOT NULL CHECK (octet_length(spec_json::text) <= 65536),
    host_id BIGINT REFERENCES hosts(id) ON DELETE RESTRICT,
    storage_pool_id TEXT REFERENCES storage_pools(id) ON DELETE RESTRICT,
    storage_location_id TEXT REFERENCES storage_locations(id) ON DELETE RESTRICT,
    object_endpoint_revision_id TEXT REFERENCES object_endpoint_revisions(id) ON DELETE RESTRICT,
    credential_kind TEXT NOT NULL CHECK (credential_kind IN (
        'none', 'data_key', 'pbs_token', 'pbs_token_data_key'
    )),
    credential_ciphertext BYTEA NOT NULL DEFAULT decode('', 'hex'),
    cipher_version BIGINT NOT NULL DEFAULT 0 CHECK (cipher_version >= 0),
    key_version BIGINT NOT NULL DEFAULT 0 CHECK (key_version >= 0),
    encryption_required BOOLEAN NOT NULL,
    published_at TIMESTAMPTZ NOT NULL,
    published_by TEXT NOT NULL CHECK (published_by <> ''),
    UNIQUE (repository_id, revision_number),
    UNIQUE (id, repository_id),
    CHECK (
        (driver = 'provider_storage' AND host_id IS NOT NULL
            AND (storage_pool_id IS NOT NULL) <> (storage_location_id IS NOT NULL)
            AND object_endpoint_revision_id IS NULL)
        OR (driver = 'object' AND host_id IS NULL AND storage_pool_id IS NULL
            AND storage_location_id IS NULL AND object_endpoint_revision_id IS NOT NULL)
        OR (driver = 'pbs' AND host_id IS NULL AND storage_pool_id IS NULL
            AND storage_location_id IS NULL AND object_endpoint_revision_id IS NULL)
    ),
    CHECK ((credential_kind = 'none') = (octet_length(credential_ciphertext) = 0)),
    CHECK ((octet_length(credential_ciphertext) = 0) = (cipher_version = 0 AND key_version = 0))
);

CREATE FUNCTION enforce_backup_repository_revisions_rotation_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT (
        OLD.id = NEW.id
        AND OLD.repository_id = NEW.repository_id
        AND OLD.revision_number = NEW.revision_number
        AND OLD.driver = NEW.driver
        AND OLD.spec_json = NEW.spec_json
        AND OLD.host_id IS NOT DISTINCT FROM NEW.host_id
        AND OLD.storage_pool_id IS NOT DISTINCT FROM NEW.storage_pool_id
        AND OLD.storage_location_id IS NOT DISTINCT FROM NEW.storage_location_id
        AND OLD.object_endpoint_revision_id IS NOT DISTINCT FROM NEW.object_endpoint_revision_id
        AND OLD.credential_kind = NEW.credential_kind
        AND OLD.encryption_required = NEW.encryption_required
        AND OLD.published_at = NEW.published_at
        AND OLD.published_by = NEW.published_by
        AND OLD.key_version <> NEW.key_version
        AND EXISTS (
            SELECT 1 FROM credential_key_rotations rotation
            WHERE rotation.outcome = 'pending' AND rotation.phase = 'staged'
              AND rotation.target_version = NEW.key_version
        )
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'BackupRepositoryRevision is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER backup_repository_revisions_rotation_only
BEFORE UPDATE ON backup_repository_revisions
FOR EACH ROW EXECUTE FUNCTION enforce_backup_repository_revisions_rotation_only();

CREATE TRIGGER backup_repository_revisions_immutable_delete
BEFORE DELETE ON backup_repository_revisions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('BackupRepositoryRevision is immutable');

CREATE TABLE server_backup_schedule_revisions (
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    revision BIGINT NOT NULL CHECK (revision > 0),
    backup_plan_revision_id TEXT NOT NULL REFERENCES backup_plan_revisions(id) ON DELETE RESTRICT,
    repository_id TEXT REFERENCES backup_repositories(id) ON DELETE RESTRICT,
    enabled BOOLEAN NOT NULL,
    interval_hours BIGINT NOT NULL CHECK (interval_hours >= 0),
    start_minute_utc BIGINT NOT NULL CHECK (start_minute_utc >= 0 AND start_minute_utc < 1440),
    anchor_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL,
    updated_by TEXT NOT NULL CHECK (updated_by <> ''),
    PRIMARY KEY (server_id, revision),
    CHECK ((enabled = TRUE) = (repository_id IS NOT NULL AND interval_hours > 0 AND anchor_at IS NOT NULL)),
    CHECK (enabled = TRUE OR (repository_id IS NULL AND interval_hours = 0 AND anchor_at IS NULL))
);

CREATE TRIGGER server_backup_schedule_revisions_immutable
BEFORE UPDATE OR DELETE ON server_backup_schedule_revisions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('ServerBackupScheduleRevision is immutable');

CREATE TABLE backups (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL,
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    repository_revision_id TEXT NOT NULL REFERENCES backup_repository_revisions(id) ON DELETE RESTRICT,
    object_id TEXT NOT NULL CHECK (object_id <> ''),
    digest TEXT NOT NULL CHECK (digest = '' OR (digest LIKE 'sha256:%' AND length(digest) = 71)),
    size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
    consistency TEXT NOT NULL CHECK (consistency IN ('crash_consistent', 'guest_frozen')),
    method TEXT NOT NULL CHECK (method IN ('full', 'incremental')),
    base_backup_id TEXT REFERENCES backups(id) ON DELETE RESTRICT,
    chain_root_id TEXT NOT NULL REFERENCES backups(id) ON DELETE RESTRICT CHECK (chain_root_id <> ''),
    chain_depth BIGINT NOT NULL CHECK (chain_depth >= 0 AND chain_depth <= 64),
    checkpoint TEXT NOT NULL DEFAULT '' CHECK (length(checkpoint) <= 128),
    native_config_revision_id TEXT,
    native_config_digest TEXT CHECK (
        native_config_digest IS NULL OR
        length(native_config_digest) = 71 AND substr(native_config_digest, 1, 7) = 'sha256:'
    ),
    native_provider_revision TEXT CHECK (
        native_provider_revision IS NULL OR
        length(native_provider_revision) = 71 AND substr(native_provider_revision, 1, 7) = 'sha256:'
    ),
    native_artifact_set_digest TEXT CHECK (
        native_artifact_set_digest IS NULL OR
        length(native_artifact_set_digest) = 71 AND substr(native_artifact_set_digest, 1, 7) = 'sha256:'
    ),
    volume_manifest_json JSONB NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('creating', 'ready', 'failed', 'missing', 'deleting')),
    health TEXT NOT NULL CHECK (health IN ('pending', 'healthy', 'corrupt', 'missing')),
    operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    verified_at TIMESTAMPTZ,
    health_checked_at TIMESTAMPTZ,
    deleted_at TIMESTAMPTZ,
    UNIQUE (operation_id),
    UNIQUE (repository_revision_id, object_id),
    CHECK ((native_config_revision_id IS NULL) = (native_config_digest IS NULL)),
    CHECK ((native_config_revision_id IS NULL) = (native_provider_revision IS NULL)),
    CHECK (
        (method = 'full' AND base_backup_id IS NULL
            AND chain_root_id = id AND chain_depth = 0)
        OR (method = 'incremental' AND base_backup_id IS NOT NULL
            AND base_backup_id <> id AND chain_root_id <> id
            AND chain_depth > 0 AND checkpoint <> '')
    ),
    CHECK ((health = 'pending') = (health_checked_at IS NULL)),
    CHECK (state <> 'ready' OR health <> 'pending'),
    CHECK (state <> 'missing' OR health = 'missing'),
    CHECK (state <> 'ready' OR native_config_revision_id IS NULL OR native_artifact_set_digest IS NOT NULL),
    CHECK (state <> 'ready' OR (verified_at IS NOT NULL
        AND digest LIKE 'sha256:%' AND length(digest) = 71 AND size_bytes > 0)),
    CHECK (state <> 'deleting' OR deleted_at IS NULL),
    FOREIGN KEY (server_id, binding_generation)
        REFERENCES server_bindings(server_id, generation) ON DELETE RESTRICT,
    FOREIGN KEY (server_id, native_config_revision_id)
        REFERENCES native_config_revisions(server_id, id) ON DELETE RESTRICT
);

CREATE INDEX idx_backups_server_created
    ON backups(server_id, created_at DESC, id DESC);

CREATE FUNCTION enforce_backups_validate_insert() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM server_bindings binding
        JOIN backup_repository_revisions revision ON revision.id = NEW.repository_revision_id
        JOIN backup_repositories repository ON repository.id = revision.repository_id
        WHERE binding.server_id = NEW.server_id
          AND binding.generation = NEW.binding_generation
          AND (revision.driver <> 'provider_storage' OR binding.host_id = revision.host_id)
          -- A receipt records work already authorized on the original Host.
          AND (repository.lifecycle = 'active' OR (repository.lifecycle = 'retired' AND EXISTS (
              SELECT 1 FROM node_schedule_occurrences occurrence
              WHERE occurrence.operation_id = NEW.operation_id
                AND occurrence.node_intent #>> '{repository,repository_revision_id}' = revision.id
          )))
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'Backup Repository does not belong to the captured Host';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER backups_validate_insert
BEFORE INSERT ON backups
FOR EACH ROW EXECUTE FUNCTION enforce_backups_validate_insert();

CREATE FUNCTION enforce_backups_validate_provider_configuration() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM server_bindings binding
        WHERE binding.server_id = NEW.server_id
          AND binding.generation = NEW.binding_generation
          AND ((binding.backend_kind = 'native_qemu') = (NEW.native_config_revision_id IS NOT NULL))
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'Backup configuration does not match Provider kind';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER backups_validate_provider_configuration
BEFORE INSERT ON backups
FOR EACH ROW EXECUTE FUNCTION enforce_backups_validate_provider_configuration();

CREATE FUNCTION enforce_backups_validate_lineage() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.base_backup_id IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM backups base
        JOIN backup_repository_revisions base_revision ON base_revision.id = base.repository_revision_id
        JOIN backup_repository_revisions child_revision ON child_revision.id = NEW.repository_revision_id
        WHERE base.id = NEW.base_backup_id
          AND base.server_id = NEW.server_id
          AND base.state = 'ready'
          AND base.created_at < NEW.created_at
          AND base_revision.repository_id = child_revision.repository_id
          AND base.chain_root_id = NEW.chain_root_id
          AND base.chain_depth + 1 = NEW.chain_depth
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'Backup base lineage is invalid';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER backups_validate_lineage
BEFORE INSERT ON backups
FOR EACH ROW EXECUTE FUNCTION enforce_backups_validate_lineage();

CREATE TRIGGER backups_transition
BEFORE UPDATE ON backups
FOR EACH ROW
WHEN (
    OLD.id <> NEW.id
    OR OLD.server_id <> NEW.server_id
    OR OLD.binding_generation <> NEW.binding_generation
    OR OLD.repository_revision_id <> NEW.repository_revision_id
    OR OLD.method <> NEW.method
    OR OLD.base_backup_id IS DISTINCT FROM NEW.base_backup_id
    OR OLD.chain_root_id <> NEW.chain_root_id
    OR OLD.chain_depth <> NEW.chain_depth
    OR OLD.checkpoint <> NEW.checkpoint
    OR OLD.native_config_revision_id IS DISTINCT FROM NEW.native_config_revision_id
    OR OLD.native_config_digest IS DISTINCT FROM NEW.native_config_digest
    OR OLD.native_provider_revision IS DISTINCT FROM NEW.native_provider_revision
    OR (OLD.native_artifact_set_digest IS DISTINCT FROM NEW.native_artifact_set_digest AND NOT (
        OLD.state = 'creating' AND NEW.state = 'ready'
        AND OLD.native_artifact_set_digest IS NULL
        AND NEW.native_artifact_set_digest IS NOT NULL
    ))
    OR (OLD.object_id <> NEW.object_id AND NOT (
        OLD.state = 'creating' AND NEW.state = 'ready'
    ))
    OR OLD.operation_id <> NEW.operation_id
    OR OLD.created_at <> NEW.created_at
    OR NEW.health_checked_at IS NOT NULL AND OLD.health_checked_at IS NOT NULL
        AND NEW.health_checked_at < OLD.health_checked_at
    OR OLD.verified_at IS NOT NULL AND (
        OLD.digest <> NEW.digest OR OLD.size_bytes <> NEW.size_bytes
        OR OLD.consistency <> NEW.consistency OR OLD.volume_manifest_json <> NEW.volume_manifest_json
        OR OLD.verified_at <> NEW.verified_at
    )
    OR OLD.state = 'missing' AND NEW.state <> 'missing'
    OR OLD.state = 'deleting' AND NEW.state NOT IN ('deleting', 'ready', 'missing')
    OR OLD.state = 'failed' AND NEW.state NOT IN ('failed', 'deleting')
    OR OLD.state = 'creating' AND NEW.state NOT IN ('creating', 'ready', 'failed', 'missing')
    OR OLD.state = 'ready' AND NEW.state NOT IN ('ready', 'missing', 'deleting')
)
EXECUTE FUNCTION reject_row_mutation('invalid Backup transition');

-- Meter sources and the usage ledger
CREATE TABLE meter_sources (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL,
    nic_id TEXT NOT NULL REFERENCES server_nics(id) ON DELETE RESTRICT CHECK (nic_id <> ''),
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    host_id BIGINT NOT NULL,
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    installation_id TEXT NOT NULL CHECK (installation_id <> ''),
    host_boot_id TEXT NOT NULL CHECK (host_boot_id <> ''),
    network_namespace TEXT NOT NULL CHECK (network_namespace <> ''),
    interface_index BIGINT NOT NULL CHECK (interface_index > 0),
    nic_mac MACADDR NOT NULL,
    interface_mac MACADDR NOT NULL,
    counter_epoch BIGINT NOT NULL CHECK (counter_epoch > 0),
    counts_toward_allowance BOOLEAN NOT NULL,
    calibration_id TEXT NOT NULL CHECK (calibration_id IN (
        'pve_qemu_tap_bridge_v1', 'pve_lxc_veth_bridge_v1', 'native_qemu_tap_bridge_v1'
    )),
    diagnostic_name TEXT NOT NULL DEFAULT '',
    started_at TIMESTAMPTZ NOT NULL,
    ended_at TIMESTAMPTZ,
    end_recorded_at TIMESTAMPTZ CHECK (end_recorded_at IS NULL OR ended_at IS NOT NULL),
    end_boundary TEXT NOT NULL DEFAULT '' CHECK (end_boundary IN (
        '', 'interface', 'server_stop', 'migration', 'host_restart', 'node_update'
    )),
    end_state TEXT NOT NULL DEFAULT '' CHECK (end_state IN ('', 'complete', 'incomplete')),
    end_reason TEXT NOT NULL DEFAULT '' CHECK (length(end_reason) <= 128),
    UNIQUE (server_id, nic_id, binding_generation, counter_epoch),
    CHECK ((ended_at IS NULL) = (end_state = '')),
    CHECK ((ended_at IS NULL) = (end_boundary = '')),
    CHECK (ended_at IS NULL OR ended_at >= started_at),
    CHECK (end_state <> 'complete' OR end_reason = ''),
    CHECK (end_state <> 'incomplete' OR end_reason <> ''),
    FOREIGN KEY (server_id, binding_generation)
        REFERENCES server_bindings(server_id, generation) ON DELETE RESTRICT,
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX idx_meter_sources_current_nic
    ON meter_sources(server_id, nic_id)
    WHERE ended_at IS NULL;

CREATE INDEX idx_meter_sources_host
    ON meter_sources(host_id, installation_id, started_at DESC, id DESC);

CREATE INDEX idx_meter_sources_counted_server
    ON meter_sources(server_id, started_at)
    WHERE counts_toward_allowance;

CREATE TRIGGER meter_sources_close_only
BEFORE UPDATE ON meter_sources
FOR EACH ROW
WHEN (
    OLD.id <> NEW.id
    OR OLD.server_id <> NEW.server_id
    OR OLD.nic_id <> NEW.nic_id
    OR OLD.provider_id <> NEW.provider_id
    OR OLD.host_id <> NEW.host_id
    OR OLD.binding_generation <> NEW.binding_generation
    OR OLD.installation_id <> NEW.installation_id
    OR OLD.host_boot_id <> NEW.host_boot_id
    OR OLD.network_namespace <> NEW.network_namespace
    OR OLD.interface_index <> NEW.interface_index
    OR OLD.nic_mac <> NEW.nic_mac
    OR OLD.interface_mac <> NEW.interface_mac
    OR OLD.counter_epoch <> NEW.counter_epoch
    OR OLD.counts_toward_allowance <> NEW.counts_toward_allowance
    OR OLD.calibration_id <> NEW.calibration_id
    OR OLD.diagnostic_name <> NEW.diagnostic_name
    OR OLD.started_at <> NEW.started_at
    OR OLD.ended_at IS NOT NULL
    OR NEW.ended_at IS NULL
    OR OLD.end_boundary <> ''
    OR NEW.end_boundary NOT IN ('interface', 'server_stop', 'migration', 'host_restart', 'node_update')
    OR NEW.ended_at < OLD.started_at
    OR OLD.end_state <> ''
    OR NEW.end_state NOT IN ('complete', 'incomplete')
    OR (NEW.end_state = 'complete' AND NEW.end_reason <> '')
    OR (NEW.end_state = 'incomplete' AND NEW.end_reason = '')
)
EXECUTE FUNCTION reject_row_mutation('meter source history is immutable');

CREATE TRIGGER meter_sources_immutable_delete
BEFORE DELETE ON meter_sources
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('meter source history is immutable');

CREATE TABLE usage_readiness (
    server_id TEXT PRIMARY KEY REFERENCES servers(id) ON DELETE RESTRICT,
    state TEXT NOT NULL CHECK (state IN ('ready', 'blocked')),
    reason_code TEXT NOT NULL CHECK (reason_code IN (
        '', 'activation_pending', 'binding_missing', 'meter_source_pending'
    )),
    generation BIGINT NOT NULL CHECK (generation > 0),
    pending_plan_revision_id TEXT REFERENCES plan_revisions(id) ON DELETE RESTRICT,
    activation_actor_id TEXT NOT NULL DEFAULT '',
    requested_at TIMESTAMPTZ NOT NULL,
    activated_at TIMESTAMPTZ,
    evaluated_at TIMESTAMPTZ NOT NULL,
    UNIQUE (server_id, generation),
    CHECK ((state = 'ready') = (reason_code = '')),
    CHECK ((pending_plan_revision_id IS NULL) = (activation_actor_id = '')),
    CHECK (activated_at IS NULL OR pending_plan_revision_id IS NOT NULL)
);

CREATE TABLE usage_readiness_nics (
    server_id TEXT NOT NULL,
    generation BIGINT NOT NULL CHECK (generation > 0),
    nic_id TEXT NOT NULL REFERENCES server_nics(id) ON DELETE RESTRICT,
    meter_source_id TEXT REFERENCES meter_sources(id) ON DELETE RESTRICT,
    PRIMARY KEY (server_id, nic_id),
    FOREIGN KEY (server_id, generation) REFERENCES usage_readiness(server_id, generation) ON DELETE RESTRICT
);

CREATE TABLE usage_records (
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    installation_id TEXT NOT NULL CHECK (installation_id <> ''),
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    source_id TEXT NOT NULL REFERENCES meter_sources(id) ON DELETE RESTRICT,
    counter_epoch BIGINT NOT NULL CHECK (counter_epoch > 0),
    observed_at TIMESTAMPTZ NOT NULL,
    monotonic_nanos BIGINT NOT NULL CHECK (monotonic_nanos >= 0),
    ingress_bytes BIGINT NOT NULL CHECK (ingress_bytes >= 0),
    egress_bytes BIGINT NOT NULL CHECK (egress_bytes >= 0),
    boundary TEXT NOT NULL DEFAULT ''
        CHECK (boundary IN (
            '', 'source_start', 'cycle', 'interface',
            'server_stop', 'migration', 'host_restart', 'node_update'
        )),
    boundary_at TIMESTAMPTZ,
    record_version BIGINT NOT NULL CHECK (record_version > 0),
    checksum TEXT NOT NULL CHECK (checksum <> ''),
    CHECK ((boundary = '') = (boundary_at IS NULL)),
    CHECK (boundary_at IS NULL OR boundary_at <= observed_at)
);

-- A source identifies one immutable counter epoch.
CREATE INDEX idx_usage_records_source
    ON usage_records(source_id, observed_at, sequence);

CREATE INDEX idx_usage_records_source_sequence
    ON usage_records(source_id, sequence DESC, observed_at DESC);

CREATE INDEX idx_usage_records_host
    ON usage_records(host_id, observed_at);

CREATE TRIGGER usage_records_immutable_update
BEFORE UPDATE ON usage_records
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('usage record is immutable');

CREATE TABLE usage_ack_watermarks (
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    installation_id TEXT NOT NULL CHECK (installation_id <> ''),
    contiguous_sequence BIGINT NOT NULL CHECK (contiguous_sequence >= 0),
    replayed_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (host_id, installation_id)
);

CREATE TRIGGER usage_ack_watermarks_monotonic
BEFORE UPDATE ON usage_ack_watermarks
FOR EACH ROW
WHEN (
    OLD.host_id <> NEW.host_id
    OR OLD.installation_id <> NEW.installation_id
    OR NEW.contiguous_sequence < OLD.contiguous_sequence
)
EXECUTE FUNCTION reject_row_mutation('usage ACK watermark cannot move backward');

CREATE TABLE usage_gaps (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    installation_id TEXT NOT NULL CHECK (installation_id <> ''),
    first_missing_sequence BIGINT NOT NULL CHECK (first_missing_sequence > 0),
    last_missing_sequence BIGINT NOT NULL CHECK (last_missing_sequence >= first_missing_sequence),
    observed_after TIMESTAMPTZ,
    observed_before TIMESTAMPTZ,
    reason TEXT NOT NULL CHECK (reason <> ''),
    detected_at TIMESTAMPTZ NOT NULL,
    resolved_at TIMESTAMPTZ,
    resolution TEXT NOT NULL DEFAULT '',
    UNIQUE (host_id, installation_id, first_missing_sequence),
    CHECK ((resolved_at IS NULL) = (resolution = '')),
    CHECK (observed_after IS NULL OR observed_before IS NULL OR observed_after <= observed_before)
);

CREATE INDEX idx_usage_gaps_unresolved_time
    ON usage_gaps(host_id, observed_after, observed_before)
    WHERE resolved_at IS NULL;

CREATE TABLE usage_rejections (
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    installation_id TEXT NOT NULL CHECK (installation_id <> ''),
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    source_id TEXT NOT NULL CHECK (source_id <> ''),
    observed_at TIMESTAMPTZ NOT NULL,
    reason TEXT NOT NULL CHECK (reason <> '' AND length(reason) <= 512),
    checksum TEXT NOT NULL CHECK (checksum <> ''),
    detected_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (host_id, installation_id, sequence)
);

CREATE INDEX idx_usage_rejections_source_time
    ON usage_rejections(source_id, observed_at);

CREATE TRIGGER usage_rejections_immutable_update
BEFORE UPDATE ON usage_rejections
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('usage rejection is immutable');

CREATE TABLE meter_integrity_events (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    installation_id TEXT NOT NULL CHECK (installation_id <> ''),
    started_at TIMESTAMPTZ NOT NULL,
    reason TEXT NOT NULL CHECK (reason <> '' AND length(reason) <= 128),
    detected_at TIMESTAMPTZ NOT NULL,
    resolved_at TIMESTAMPTZ,
    resolution TEXT NOT NULL DEFAULT '',
    UNIQUE (host_id, installation_id, started_at, reason),
    CHECK ((resolved_at IS NULL) = (resolution = ''))
);

CREATE INDEX idx_meter_integrity_events_unresolved
    ON meter_integrity_events(host_id, installation_id, started_at)
    WHERE resolved_at IS NULL;

-- Usage cycles, settlement and retention
CREATE TABLE usage_cycles (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    plan_revision_id TEXT NOT NULL REFERENCES plan_revisions(id) ON DELETE RESTRICT,
    entitlement_id TEXT NOT NULL REFERENCES server_entitlements(id) ON DELETE RESTRICT,
    policy_host_id BIGINT NOT NULL,
    traffic_policy_revision BIGINT NOT NULL CHECK (traffic_policy_revision > 0),
    started_at TIMESTAMPTZ NOT NULL,
    scheduled_end_at TIMESTAMPTZ NOT NULL CHECK (scheduled_end_at > started_at),
    ends_at TIMESTAMPTZ NOT NULL CHECK (ends_at > started_at),
    cycle_months BIGINT NOT NULL CHECK (cycle_months BETWEEN 1 AND 12),
    direction TEXT NOT NULL CHECK (direction IN ('ingress', 'egress', 'both')),
    state TEXT NOT NULL CHECK (state IN ('open', 'closing', 'ready', 'finalized')),
    completeness TEXT CHECK (completeness IN ('complete', 'incomplete')),
    incomplete_reason TEXT NOT NULL DEFAULT '',
    ingress_bytes BIGINT NOT NULL CHECK (ingress_bytes >= 0),
    egress_bytes BIGINT NOT NULL CHECK (egress_bytes >= 0),
    counted_bytes BIGINT NOT NULL CHECK (counted_bytes >= 0),
    included_bytes BIGINT NOT NULL CHECK (included_bytes >= 0),
    warning_thresholds_json JSONB NOT NULL,
    enforcement TEXT NOT NULL CHECK (enforcement IN ('none', 'rate_limit', 'disconnect')),
    enforcement_rate_kbps BIGINT NOT NULL CHECK (enforcement_rate_kbps BETWEEN 0 AND 100000000),
    overage_bytes BIGINT NOT NULL CHECK (overage_bytes >= 0),
    quota_binding_generation BIGINT NOT NULL DEFAULT 0 CHECK (quota_binding_generation >= 0),
    quota_carry_binding_generation BIGINT NOT NULL DEFAULT 0 CHECK (quota_carry_binding_generation >= 0),
    quota_carry_ingress_bytes BIGINT NOT NULL DEFAULT 0 CHECK (quota_carry_ingress_bytes >= 0),
    quota_carry_egress_bytes BIGINT NOT NULL DEFAULT 0 CHECK (quota_carry_egress_bytes >= 0),
    quota_counted_bytes BIGINT NOT NULL DEFAULT 0 CHECK (quota_counted_bytes >= 0),
    quota_reached_thresholds_json JSONB NOT NULL DEFAULT '[]',
    quota_active_sources BIGINT NOT NULL DEFAULT 0 CHECK (quota_active_sources BETWEEN 0 AND 8),
    quota_enforced BOOLEAN NOT NULL DEFAULT FALSE,
    quota_observed_at TIMESTAMPTZ,
    quota_applied_at TIMESTAMPTZ,
    quota_error_code TEXT NOT NULL DEFAULT '' CHECK (length(quota_error_code) <= 128),
    finalized_at TIMESTAMPTZ,
    UNIQUE (server_id, started_at),
    CHECK (ends_at <= scheduled_end_at),
    CHECK ((completeness = 'incomplete') = (incomplete_reason <> '')),
    CHECK ((state = 'finalized') = (finalized_at IS NOT NULL)),
    CHECK (
        (enforcement = 'none' AND enforcement_rate_kbps = 0)
        OR (enforcement = 'rate_limit' AND enforcement_rate_kbps > 0)
        OR (enforcement = 'disconnect' AND enforcement_rate_kbps = 0)
    ),
    FOREIGN KEY (policy_host_id, traffic_policy_revision)
        REFERENCES host_traffic_policy_revisions(host_id, revision) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX idx_usage_cycles_open_server
    ON usage_cycles(server_id)
    WHERE state = 'open';

CREATE INDEX idx_usage_cycles_started
    ON usage_cycles(started_at DESC, id DESC);

CREATE INDEX idx_usage_cycles_pending
    ON usage_cycles(state, ends_at, id)
    WHERE state IN ('closing', 'ready');

CREATE INDEX idx_usage_cycles_retention
    ON usage_cycles(finalized_at, id)
    WHERE state = 'finalized';

CREATE TRIGGER usage_cycles_finalized_immutable
BEFORE UPDATE ON usage_cycles
FOR EACH ROW
WHEN (OLD.state = 'finalized')
EXECUTE FUNCTION reject_row_mutation('finalized usage cycle is immutable');

CREATE FUNCTION enforce_usage_cycles_transition() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.owner_id <> NEW.owner_id AND (
        (to_jsonb(OLD) - 'owner_id') <> (to_jsonb(NEW) - 'owner_id')
        OR NOT EXISTS (SELECT 1 FROM server_assignments assignment
            WHERE assignment.server_id = NEW.server_id AND assignment.owner_id = NEW.owner_id
              AND assignment.cancelled_at IS NULL AND assignment.effective_until IS NULL
              AND assignment.effective_from >= NEW.started_at AND assignment.effective_from < NEW.ends_at)
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'usage Owner can only transfer with the unchanged current period';
    END IF;
    IF OLD.id <> NEW.id
    OR OLD.server_id <> NEW.server_id
    OR OLD.plan_revision_id <> NEW.plan_revision_id
    OR OLD.entitlement_id <> NEW.entitlement_id
    OR OLD.policy_host_id <> NEW.policy_host_id
    OR OLD.traffic_policy_revision <> NEW.traffic_policy_revision
    OR OLD.started_at <> NEW.started_at
    OR OLD.scheduled_end_at <> NEW.scheduled_end_at
    OR (OLD.ends_at <> NEW.ends_at AND NOT (
        OLD.state = 'open' AND NEW.state = 'closing'
        AND NEW.ends_at <= OLD.ends_at AND NEW.ends_at > OLD.started_at
    ))
    OR OLD.cycle_months <> NEW.cycle_months
    OR OLD.direction <> NEW.direction
    OR OLD.warning_thresholds_json <> NEW.warning_thresholds_json
    OR OLD.enforcement <> NEW.enforcement
    OR OLD.enforcement_rate_kbps <> NEW.enforcement_rate_kbps
    OR (OLD.state = 'open' AND NEW.state NOT IN ('open', 'closing'))
    OR (OLD.state = 'closing' AND NEW.state NOT IN ('closing', 'ready'))
    OR (OLD.state = 'ready' AND NEW.state NOT IN ('closing', 'ready', 'finalized')) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'invalid usage cycle transition';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER usage_cycles_transition
BEFORE UPDATE ON usage_cycles
FOR EACH ROW EXECUTE FUNCTION enforce_usage_cycles_transition();

CREATE TABLE usage_cycle_sources (
    cycle_id TEXT NOT NULL REFERENCES usage_cycles(id) ON DELETE RESTRICT,
    source_id TEXT NOT NULL REFERENCES meter_sources(id) ON DELETE RESTRICT,
    started_at TIMESTAMPTZ NOT NULL,
    ended_at TIMESTAMPTZ,
    first_sequence BIGINT NOT NULL CHECK (first_sequence > 0),
    last_sequence BIGINT NOT NULL CHECK (last_sequence >= first_sequence),
    baseline_ingress_bytes BIGINT NOT NULL CHECK (baseline_ingress_bytes >= 0),
    baseline_egress_bytes BIGINT NOT NULL CHECK (baseline_egress_bytes >= 0),
    last_ingress_bytes BIGINT NOT NULL CHECK (last_ingress_bytes >= 0),
    last_egress_bytes BIGINT NOT NULL CHECK (last_egress_bytes >= 0),
    ingress_bytes BIGINT NOT NULL CHECK (ingress_bytes >= 0),
    egress_bytes BIGINT NOT NULL CHECK (egress_bytes >= 0),
    last_observed_at TIMESTAMPTZ NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('active', 'complete', 'incomplete')),
    incomplete_reason TEXT NOT NULL DEFAULT '' CHECK (length(incomplete_reason) <= 128),
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (cycle_id, source_id),
    CHECK ((state = 'active') = (ended_at IS NULL)),
    CHECK ((state = 'incomplete') = (incomplete_reason <> '')),
    CHECK (ended_at IS NULL OR ended_at >= started_at)
);

CREATE INDEX idx_usage_cycle_sources_latest
    ON usage_cycle_sources(cycle_id, last_observed_at, source_id);

CREATE TRIGGER usage_cycle_sources_transition
BEFORE UPDATE ON usage_cycle_sources
FOR EACH ROW
WHEN (
    OLD.cycle_id <> NEW.cycle_id
    OR OLD.source_id <> NEW.source_id
    OR OLD.started_at <> NEW.started_at
    OR OLD.first_sequence <> NEW.first_sequence
    OR OLD.baseline_ingress_bytes <> NEW.baseline_ingress_bytes
    OR OLD.baseline_egress_bytes <> NEW.baseline_egress_bytes
    OR NEW.last_sequence < OLD.last_sequence
    OR NEW.last_observed_at < OLD.last_observed_at
    OR OLD.state <> 'active'
)
EXECUTE FUNCTION reject_row_mutation('usage cycle source transition is invalid');

CREATE TABLE meter_boundary_plans (
    cycle_id TEXT NOT NULL REFERENCES usage_cycles(id) ON DELETE RESTRICT,
    source_id TEXT NOT NULL REFERENCES meter_sources(id) ON DELETE RESTRICT,
    boundary_at TIMESTAMPTZ NOT NULL,
    next_attempt_at TIMESTAMPTZ NOT NULL,
    attempt_count BIGINT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    planned_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (cycle_id, source_id)
);

CREATE INDEX idx_meter_boundary_plans_due
    ON meter_boundary_plans(next_attempt_at, boundary_at, cycle_id, source_id)
    WHERE planned_at IS NULL;

CREATE TRIGGER meter_boundary_plans_identity_immutable
BEFORE UPDATE ON meter_boundary_plans
FOR EACH ROW
WHEN (
    OLD.cycle_id <> NEW.cycle_id
    OR OLD.source_id <> NEW.source_id
    OR OLD.boundary_at <> NEW.boundary_at
    OR NEW.attempt_count < OLD.attempt_count
    OR (OLD.planned_at IS NOT NULL AND (
        NEW.planned_at IS NULL OR NEW.planned_at <> OLD.planned_at
    ))
)
EXECUTE FUNCTION reject_row_mutation('meter boundary plan identity is immutable');

CREATE TABLE usage_adjustments (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    cycle_id TEXT NOT NULL REFERENCES usage_cycles(id) ON DELETE RESTRICT,
    referenced_host_id BIGINT,
    referenced_installation_id TEXT,
    referenced_sequence BIGINT,
    ingress_bytes_sign BIGINT NOT NULL DEFAULT 0 CHECK (ingress_bytes_sign IN (-1, 0, 1)),
    ingress_bytes_magnitude BIGINT NOT NULL CHECK (ingress_bytes_magnitude >= 0),
    egress_bytes_sign BIGINT NOT NULL DEFAULT 0 CHECK (egress_bytes_sign IN (-1, 0, 1)),
    egress_bytes_magnitude BIGINT NOT NULL CHECK (egress_bytes_magnitude >= 0),
    actor_kind TEXT NOT NULL CHECK (actor_kind IN ('user', 'api_token', 'system')),
    actor_id TEXT NOT NULL CHECK (actor_id <> ''),
    reason TEXT NOT NULL CHECK (reason <> ''),
    created_at TIMESTAMPTZ NOT NULL,
    CHECK (
        (referenced_host_id IS NULL AND referenced_installation_id IS NULL AND referenced_sequence IS NULL)
        OR (referenced_host_id IS NOT NULL AND referenced_installation_id IS NOT NULL AND referenced_sequence IS NOT NULL)
    ),
    CHECK ((ingress_bytes_sign = 0) = (ingress_bytes_magnitude = 0)),
    CHECK ((egress_bytes_sign = 0) = (egress_bytes_magnitude = 0)),
    CHECK (ingress_bytes_sign <> 0 OR egress_bytes_sign <> 0)
);

CREATE TRIGGER usage_adjustments_immutable_update
BEFORE UPDATE ON usage_adjustments
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('usage adjustment is immutable');

CREATE TABLE usage_line_items (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    cycle_id TEXT NOT NULL REFERENCES usage_cycles(id) ON DELETE RESTRICT,
    kind TEXT NOT NULL CHECK (kind IN ('included', 'overage', 'adjustment')),
    quantity_sign BIGINT NOT NULL DEFAULT 1 CHECK (quantity_sign IN (-1, 0, 1)),
    quantity_bytes BIGINT NOT NULL CHECK (quantity_bytes >= 0),
    adjustment_id TEXT REFERENCES usage_adjustments(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    CHECK ((kind = 'adjustment') = (adjustment_id IS NOT NULL)),
    CHECK (kind = 'adjustment' OR quantity_sign = 1),
    CHECK ((quantity_sign = 0) = (quantity_bytes = 0))
);

CREATE INDEX idx_usage_line_items_cycle
    ON usage_line_items(cycle_id);

CREATE TRIGGER usage_line_items_immutable_update
BEFORE UPDATE ON usage_line_items
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('usage line item is immutable');

CREATE TABLE usage_intervals (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    cycle_id TEXT NOT NULL REFERENCES usage_cycles(id) ON DELETE RESTRICT,
    source_id TEXT NOT NULL REFERENCES meter_sources(id) ON DELETE RESTRICT,
    started_at TIMESTAMPTZ NOT NULL,
    ended_at TIMESTAMPTZ NOT NULL CHECK (ended_at > started_at),
    first_sequence BIGINT NOT NULL CHECK (first_sequence > 0),
    last_sequence BIGINT NOT NULL CHECK (last_sequence >= first_sequence),
    ingress_bytes BIGINT NOT NULL CHECK (ingress_bytes >= 0),
    egress_bytes BIGINT NOT NULL CHECK (egress_bytes >= 0),
    completeness TEXT NOT NULL CHECK (completeness IN ('complete', 'incomplete')),
    incomplete_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE (cycle_id, source_id, first_sequence, last_sequence),
    CHECK ((completeness = 'incomplete') = (incomplete_reason <> ''))
);

CREATE TRIGGER usage_intervals_immutable_update
BEFORE UPDATE ON usage_intervals
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('usage interval is immutable');

CREATE TABLE usage_rollups (
    source_id TEXT NOT NULL REFERENCES meter_sources(id) ON DELETE RESTRICT,
    resolution TEXT NOT NULL CHECK (resolution IN ('hour', 'day')),
    bucket_at TIMESTAMPTZ NOT NULL,
    ingress_bytes BIGINT NOT NULL CHECK (ingress_bytes >= 0),
    egress_bytes BIGINT NOT NULL CHECK (egress_bytes >= 0),
    first_sequence BIGINT NOT NULL CHECK (first_sequence > 0),
    last_sequence BIGINT NOT NULL CHECK (last_sequence >= first_sequence),
    completeness TEXT NOT NULL CHECK (completeness IN ('complete', 'incomplete')),
    checksum TEXT NOT NULL CHECK (length(checksum) = 71 AND checksum LIKE 'sha256:%'),
    created_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (source_id, resolution, bucket_at)
);

CREATE INDEX idx_usage_rollups_retention
    ON usage_rollups(resolution, bucket_at);

CREATE TRIGGER usage_rollups_immutable_update
BEFORE UPDATE ON usage_rollups
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('usage rollup is immutable');

-- Normal ingestion checks one current counter per source, independent of
-- the number of hourly chunks. Retention anchors serve historical reads.
CREATE TABLE usage_counter_heads (
    source_id TEXT PRIMARY KEY REFERENCES meter_sources(id) ON DELETE RESTRICT,
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    observed_at TIMESTAMPTZ NOT NULL,
    monotonic_nanos BIGINT NOT NULL CHECK (monotonic_nanos >= 0),
    ingress_bytes BIGINT NOT NULL CHECK (ingress_bytes >= 0),
    egress_bytes BIGINT NOT NULL CHECK (egress_bytes >= 0),
    boundary TEXT NOT NULL
);

CREATE TABLE usage_counter_anchors (
    source_id TEXT PRIMARY KEY REFERENCES meter_sources(id) ON DELETE RESTRICT,
    sequence BIGINT NOT NULL CHECK (sequence > 0),
    observed_at TIMESTAMPTZ NOT NULL,
    monotonic_nanos BIGINT NOT NULL CHECK (monotonic_nanos >= 0),
    ingress_bytes BIGINT NOT NULL CHECK (ingress_bytes >= 0),
    egress_bytes BIGINT NOT NULL CHECK (egress_bytes >= 0),
    boundary TEXT NOT NULL DEFAULT ''
        CHECK (boundary IN (
            '', 'source_start', 'cycle', 'interface',
            'server_stop', 'migration', 'host_restart', 'node_update'
        )),
    updated_at TIMESTAMPTZ NOT NULL
);

-- Audit, webhooks and mail
CREATE TABLE audit_events (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    request_id TEXT NOT NULL CHECK (request_id <> ''),
    actor_kind TEXT NOT NULL CHECK (actor_kind IN ('user', 'api_token', 'system')),
    actor_id TEXT NOT NULL CHECK (actor_id <> ''),
    actor_role TEXT NOT NULL
        CHECK (actor_role IN ('', 'administrator', 'operator', 'support', 'viewer', 'user')),
    impersonated_user_id TEXT CHECK (impersonated_user_id IS NULL OR
        (actor_kind = 'user' AND actor_role = 'administrator' AND impersonated_user_id <> actor_id)),
    action TEXT NOT NULL CHECK (action <> ''),
    resource_kind TEXT NOT NULL CHECK (resource_kind <> ''),
    resource_id TEXT NOT NULL CHECK (resource_id <> ''),
    operation_id TEXT REFERENCES operations(id) ON DELETE RESTRICT,
    provider_id TEXT REFERENCES providers(id) ON DELETE RESTRICT,
    host_id BIGINT REFERENCES hosts(id) ON DELETE RESTRICT,
    server_id TEXT REFERENCES servers(id) ON DELETE RESTRICT,
    binding_generation BIGINT NOT NULL DEFAULT 0 CHECK (binding_generation >= 0),
    owner_id TEXT REFERENCES users(id) ON DELETE RESTRICT,
    group_id TEXT REFERENCES groups(id) ON DELETE RESTRICT,
    membership_id TEXT REFERENCES group_memberships(id) ON DELETE RESTRICT,
    membership_generation BIGINT NOT NULL DEFAULT 0 CHECK (membership_generation >= 0),
    delegation_id TEXT REFERENCES server_delegations(id) ON DELETE RESTRICT,
    delegation_generation BIGINT NOT NULL DEFAULT 0 CHECK (delegation_generation >= 0),
    before_json JSONB NOT NULL DEFAULT '{}',
    after_json JSONB NOT NULL DEFAULT '{}',
    result TEXT NOT NULL CHECK (result IN ('accepted', 'succeeded', 'failed', 'denied', 'resolved')),
    created_at TIMESTAMPTZ NOT NULL,
    CHECK ((membership_id IS NULL) = (membership_generation = 0)),
    CHECK ((delegation_id IS NULL) = (delegation_generation = 0))
);

CREATE INDEX idx_audit_events_created
    ON audit_events(created_at DESC, id DESC);

CREATE INDEX idx_audit_events_server
    ON audit_events(server_id, created_at DESC, id DESC)
    WHERE server_id IS NOT NULL;

CREATE TRIGGER audit_events_immutable
BEFORE UPDATE OR DELETE ON audit_events
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('audit event is immutable');

CREATE TABLE outbox_events (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    kind TEXT NOT NULL CHECK (kind <> ''),
    aggregate_kind TEXT NOT NULL CHECK (aggregate_kind <> ''),
    aggregate_id TEXT NOT NULL CHECK (aggregate_id <> ''),
    payload_json JSONB NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('pending', 'delivering', 'delivered', 'failed')),
    attempt_count BIGINT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    delivered_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    CHECK ((state = 'delivered') = (delivered_at IS NOT NULL))
);

CREATE INDEX idx_outbox_events_delivery
    ON outbox_events(state, next_attempt_at, created_at, id)
    WHERE state IN ('pending', 'delivering');

CREATE INDEX idx_outbox_events_created
    ON outbox_events(created_at DESC, id DESC);

CREATE TRIGGER outbox_events_transition
BEFORE UPDATE ON outbox_events
FOR EACH ROW
WHEN (
    OLD.id <> NEW.id
    OR OLD.kind <> NEW.kind
    OR OLD.aggregate_kind <> NEW.aggregate_kind
    OR OLD.aggregate_id <> NEW.aggregate_id
    OR OLD.payload_json <> NEW.payload_json
    OR OLD.created_at <> NEW.created_at
    OR NEW.attempt_count < OLD.attempt_count
    OR OLD.state = 'delivered'
    OR (OLD.state = 'pending' AND NEW.state NOT IN ('pending', 'delivering', 'delivered'))
    OR (OLD.state = 'delivering' AND NEW.state NOT IN ('pending', 'delivering', 'delivered', 'failed'))
    OR (OLD.state = 'failed' AND NEW.state NOT IN ('pending', 'failed'))
)
EXECUTE FUNCTION reject_row_mutation('invalid outbox transition');

CREATE TABLE webhook_endpoints (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    name TEXT NOT NULL UNIQUE CHECK (name <> ''),
    url TEXT NOT NULL CHECK (url <> ''),
    event_kinds_json JSONB NOT NULL,
    secret_ciphertext BYTEA NOT NULL CHECK (octet_length(secret_ciphertext) > 0),
    cipher_version BIGINT NOT NULL CHECK (cipher_version > 0),
    key_version BIGINT NOT NULL CHECK (key_version > 0),
    enabled BOOLEAN NOT NULL,
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE webhook_deliveries (
    endpoint_id TEXT NOT NULL REFERENCES webhook_endpoints(id) ON DELETE RESTRICT,
    event_id TEXT NOT NULL REFERENCES outbox_events(id) ON DELETE CASCADE,
    state TEXT NOT NULL CHECK (state IN ('pending', 'delivering', 'delivered', 'failed')),
    attempt_count BIGINT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL,
    last_status BIGINT NOT NULL DEFAULT 0 CHECK (last_status BETWEEN 0 AND 599),
    last_error_code TEXT NOT NULL DEFAULT '',
    delivered_at TIMESTAMPTZ,
    PRIMARY KEY (event_id, endpoint_id),
    CHECK ((state = 'delivered') = (delivered_at IS NOT NULL))
);

CREATE INDEX idx_webhook_deliveries_due
    ON webhook_deliveries(state, next_attempt_at, endpoint_id, event_id)
    WHERE state IN ('pending', 'delivering');

CREATE TRIGGER webhook_deliveries_transition
BEFORE UPDATE ON webhook_deliveries
FOR EACH ROW
WHEN (
    OLD.endpoint_id <> NEW.endpoint_id
    OR OLD.event_id <> NEW.event_id
    OR NEW.attempt_count < OLD.attempt_count
    OR OLD.state IN ('delivered', 'failed')
    OR (OLD.state = 'pending' AND NEW.state NOT IN ('pending', 'delivering', 'failed'))
    OR (OLD.state = 'delivering' AND NEW.state NOT IN ('pending', 'delivering', 'delivered', 'failed'))
)
EXECUTE FUNCTION reject_row_mutation('invalid webhook delivery transition');

CREATE TABLE mail_settings (
    singleton BIGINT PRIMARY KEY CHECK (singleton = 1),
    driver TEXT NOT NULL CHECK (driver IN ('disabled', 'sendmail', 'smtp')),
    host TEXT NOT NULL CHECK (length(host) <= 253),
    port BIGINT NOT NULL CHECK (port BETWEEN 1 AND 65535),
    from_email TEXT NOT NULL CHECK (length(from_email) <= 254),
    from_name TEXT NOT NULL CHECK (length(from_name) <= 128),
    username TEXT NOT NULL CHECK (length(username) <= 254),
    password_ciphertext BYTEA,
    cipher_version BIGINT,
    key_version BIGINT,
    tls_mode TEXT NOT NULL CHECK (tls_mode IN ('starttls', 'tls', 'none')),
    event_kinds_json JSONB NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK ((password_ciphertext IS NULL) = (cipher_version IS NULL)),
    CHECK ((password_ciphertext IS NULL) = (key_version IS NULL)),
    CHECK (password_ciphertext IS NULL OR octet_length(password_ciphertext) > 0),
    CHECK (driver = 'disabled' OR (from_email <> '' AND from_name <> '')),
    CHECK (driver <> 'smtp' OR host <> '')
);

CREATE TABLE mail_template_overrides (
    event_kind TEXT NOT NULL CHECK (event_kind <> ''),
    locale TEXT NOT NULL CHECK (locale IN ('zh-CN', 'en-US')),
    subject TEXT NOT NULL CHECK (subject <> '' AND length(subject) <= 256),
    body TEXT NOT NULL CHECK (body <> '' AND length(body) <= 16384),
    updated_by TEXT NOT NULL REFERENCES users(id) ON DELETE RESTRICT CHECK (updated_by <> ''),
    updated_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (event_kind, locale)
);

CREATE TABLE user_mail_preferences (
    user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE RESTRICT,
    locale TEXT NOT NULL CHECK (locale IN ('zh-CN', 'en-US')),
    disabled_event_kinds_json JSONB NOT NULL DEFAULT '[]',
    updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE mail_deliveries (
    event_id TEXT NOT NULL REFERENCES outbox_events(id) ON DELETE CASCADE,
    recipient_email TEXT NOT NULL CHECK (recipient_email <> '' AND length(recipient_email) <= 254),
    subject TEXT NOT NULL CONSTRAINT mail_deliveries_subject_check CHECK (length(subject) <= 256 AND
        (subject <> '' OR (state = 'failed' AND last_error_code = 'mail_render_failed'))),
    body TEXT NOT NULL CONSTRAINT mail_deliveries_body_check CHECK (length(body) <= 16384 AND
        (body <> '' OR (state = 'failed' AND last_error_code = 'mail_render_failed'))),
    state TEXT NOT NULL CHECK (state IN ('pending', 'delivering', 'delivered', 'failed')),
    attempt_count BIGINT NOT NULL DEFAULT 0 CHECK (attempt_count >= 0),
    next_attempt_at TIMESTAMPTZ NOT NULL,
    last_error_code TEXT NOT NULL DEFAULT '',
    delivered_at TIMESTAMPTZ,
    PRIMARY KEY (event_id, recipient_email),
    CHECK ((state = 'delivered') = (delivered_at IS NOT NULL))
);

CREATE INDEX idx_mail_deliveries_due
    ON mail_deliveries(state, next_attempt_at, event_id, recipient_email)
    WHERE state IN ('pending', 'delivering');

CREATE TRIGGER mail_deliveries_transition
BEFORE UPDATE ON mail_deliveries
FOR EACH ROW
WHEN (
    OLD.event_id <> NEW.event_id
    OR OLD.recipient_email <> NEW.recipient_email
    OR OLD.subject <> NEW.subject
    OR OLD.body <> NEW.body
    OR NEW.attempt_count < OLD.attempt_count
    OR OLD.state IN ('delivered', 'failed')
    OR (OLD.state = 'pending' AND NEW.state NOT IN ('pending', 'delivering', 'failed'))
    OR (OLD.state = 'delivering' AND NEW.state NOT IN ('pending', 'delivering', 'delivered', 'failed'))
)
EXECUTE FUNCTION reject_row_mutation('invalid mail delivery transition');

-- Provider inventory
CREATE TABLE pve_host_facts (
    host_id BIGINT PRIMARY KEY,
    provider_id TEXT NOT NULL REFERENCES provider_topologies(provider_id) ON DELETE RESTRICT,
    pve_version TEXT NOT NULL CHECK (pve_version <> ''),
    cpu_model TEXT NOT NULL DEFAULT '' CHECK (length(cpu_model) <= 256),
    cpu_types TEXT[] NOT NULL DEFAULT '{}' CHECK (cardinality(cpu_types) <= 512),
    nodes_json JSONB NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(nodes_json) = 'array'),
    observed_at TIMESTAMPTZ NOT NULL,
    network_observed_at TIMESTAMPTZ,
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE TRIGGER pve_host_facts_owner_immutable
BEFORE UPDATE ON pve_host_facts
FOR EACH ROW
WHEN (
    OLD.host_id <> NEW.host_id
    OR OLD.provider_id <> NEW.provider_id
)
EXECUTE FUNCTION reject_row_mutation('Host facts owner is immutable');

CREATE TABLE native_host_facts (
    host_id BIGINT PRIMARY KEY,
    provider_id TEXT NOT NULL,
    libvirt_version TEXT NOT NULL CHECK (libvirt_version <> ''),
    qemu_version TEXT NOT NULL CHECK (qemu_version <> ''),
    security_driver TEXT NOT NULL CHECK (security_driver IN ('apparmor', 'selinux', 'none')),
    os_id TEXT NOT NULL CHECK (os_id <> ''),
    os_version_id TEXT NOT NULL CHECK (os_version_id <> ''),
    kvm_available BOOLEAN NOT NULL DEFAULT FALSE,
    cgroup_v2 BOOLEAN NOT NULL DEFAULT FALSE,
    qemu_user TEXT NOT NULL DEFAULT '',
    qemu_user_verified BOOLEAN NOT NULL DEFAULT FALSE,
    privileged_qemu BOOLEAN NOT NULL DEFAULT FALSE,
    time_synchronized BOOLEAN NOT NULL DEFAULT FALSE,
    live_migration BOOLEAN NOT NULL,
    migration_transports TEXT[] NOT NULL CHECK (cardinality(migration_transports) <= 16),
    cpu_model TEXT NOT NULL DEFAULT '',
    host_cpu_architecture TEXT NOT NULL CHECK (host_cpu_architecture IN ('x86_64', 'aarch64')),
    host_cpu_model TEXT NOT NULL CHECK (host_cpu_model <> ''),
    host_cpu_vendor TEXT NOT NULL,
    host_cpu_features TEXT[] CHECK (cardinality(host_cpu_features) <= 1024),
    machine_capabilities_json JSONB NOT NULL DEFAULT '[]',
    observed_at TIMESTAMPTZ NOT NULL,
    network_observed_at TIMESTAMPTZ,
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE TRIGGER native_host_facts_owner_immutable
BEFORE UPDATE ON native_host_facts
FOR EACH ROW
WHEN (
    OLD.host_id <> NEW.host_id
    OR OLD.provider_id <> NEW.provider_id
)
EXECUTE FUNCTION reject_row_mutation('Host facts owner is immutable');

CREATE TABLE native_network_inventory (
    provider_id TEXT NOT NULL,
    host_id BIGINT NOT NULL,
    bridge_name TEXT NOT NULL CHECK (bridge_name <> ''),
    active BOOLEAN NOT NULL,
    interface_kind TEXT NOT NULL CHECK (interface_kind <> ''),
    members_json JSONB NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(members_json) = 'array'),
    addresses_json JSONB NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(addresses_json) = 'array'),
    vlan_aware BOOLEAN NOT NULL DEFAULT FALSE,
    observed_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (provider_id, host_id, bridge_name),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE TABLE pve_storage_inventory (
    provider_id TEXT NOT NULL,
    host_id BIGINT NOT NULL,
    storage_id TEXT NOT NULL CHECK (storage_id <> ''),
    storage_kind TEXT NOT NULL CHECK (storage_kind <> ''),
    content TEXT[] NOT NULL,
    active BOOLEAN NOT NULL,
    enabled BOOLEAN NOT NULL,
    shared BOOLEAN NOT NULL,
    total_bytes BIGINT NOT NULL CHECK (total_bytes >= 0),
    used_bytes BIGINT NOT NULL CHECK (used_bytes >= 0),
    available_bytes BIGINT NOT NULL CHECK (available_bytes >= 0),
    observed_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (provider_id, host_id, storage_id),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE TABLE pve_network_inventory (
    provider_id TEXT NOT NULL,
    host_id BIGINT NOT NULL,
    interface_name TEXT NOT NULL CHECK (interface_name <> ''),
    interface_kind TEXT NOT NULL CHECK (interface_kind <> ''),
    active BOOLEAN NOT NULL,
    vlan_aware BOOLEAN NOT NULL,
    bridge_ports_json JSONB NOT NULL,
    bond_slaves_json JSONB NOT NULL,
    vlan_parent TEXT NOT NULL DEFAULT '',
    ipv4_cidr TEXT NOT NULL DEFAULT '',
    ipv6_cidr TEXT NOT NULL DEFAULT '',
    observed_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (provider_id, host_id, interface_name),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

-- A provisioning bridge must be live, stable and, on Native, persistent.
CREATE VIEW provisioning_network_hosts AS
WITH bridges AS (
    SELECT host_id, provider_id, interface_name AS name, vlan_aware, 'pve' AS profile
    FROM pve_network_inventory
    WHERE active AND interface_kind = 'bridge'
    UNION ALL
    SELECT i.host_id, i.provider_id, i.bridge_name, i.vlan_aware, 'native_qemu'
    FROM native_network_inventory i
    JOIN host_network_configurations c ON c.host_id = i.host_id
    WHERE i.active AND i.interface_kind = 'bridge'
      AND c.observed_json->'interfaces' @> jsonb_build_array(
          jsonb_build_object('name', i.bridge_name, 'kind', 'bridge', 'autostart', true))
)
SELECT b.host_id, n.id AS network_id, n.topology
FROM network_host_bindings b
JOIN server_networks n ON n.id = b.network_id
JOIN hosts h ON h.id = b.host_id AND h.provider_id = n.provider_id
JOIN bridges i ON i.host_id = h.id AND i.provider_id = h.provider_id
    AND i.profile = h.profile AND i.name = b.bridge_name
WHERE n.anti_spoofing AND n.firewall AND n.metering
  AND (n.topology <> 'vlan_trunk' OR i.vlan_aware)
  AND NOT EXISTS (
      SELECT FROM host_network_configurations c JOIN operations o ON o.id = c.operation_id
      WHERE c.host_id = b.host_id AND o.state NOT IN ('succeeded', 'failed', 'cancelled')
        AND c.draft_json->'changes' @> jsonb_build_array(jsonb_build_object('name', b.bridge_name))
  );

-- Leave room for a full Host refresh to update rows on their original pages.
CREATE TABLE backend_inventory (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    host_id BIGINT NOT NULL,
    backend_kind TEXT NOT NULL CHECK (backend_kind IN ('pve_qemu', 'pve_lxc', 'native_qemu')),
    backend_ref TEXT NOT NULL CHECK (backend_ref <> ''),
    display_name TEXT NOT NULL DEFAULT '',
    template BOOLEAN NOT NULL,
    marker_server_id TEXT NOT NULL DEFAULT '',
    marker_generation BIGINT NOT NULL DEFAULT 0 CHECK (marker_generation >= 0),
    marker_incarnation_id TEXT NOT NULL DEFAULT '',
    classification TEXT NOT NULL
        CHECK (classification IN ('bound', 'unclaimed', 'conflict', 'missing', 'drift')),
    drift_kinds_json JSONB NOT NULL DEFAULT '[]'
        CHECK (jsonb_typeof(drift_kinds_json) = 'array'),
    config_revision TEXT NOT NULL DEFAULT '',
    observed_json JSONB NOT NULL DEFAULT '{}',
    native_observation_hash BYTEA CHECK (octet_length(native_observation_hash) = 32),
    observed_at TIMESTAMPTZ NOT NULL,
    CONSTRAINT backend_inventory_provider_host_kind_ref_key
        UNIQUE (provider_id, host_id, backend_kind, backend_ref),
    CHECK ((marker_server_id = '') = (marker_generation = 0 AND marker_incarnation_id = '')),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
) WITH (fillfactor = 45);

CREATE INDEX idx_backend_inventory_marker
    ON backend_inventory(provider_id, marker_server_id)
    WHERE marker_server_id <> '' AND classification <> 'missing';

CREATE INDEX idx_backend_inventory_classification
    ON backend_inventory(provider_id, classification, host_id, backend_kind, backend_ref);

CREATE TABLE media_inventory (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    host_id BIGINT,
    storage_pool_id TEXT REFERENCES storage_pools(id) ON DELETE RESTRICT,
    kind TEXT NOT NULL CHECK (kind IN ('iso', 'template', 'backup')),
    backend_ref TEXT NOT NULL CHECK (backend_ref <> ''),
    display_name TEXT NOT NULL DEFAULT '',
    size_bytes BIGINT NOT NULL CHECK (size_bytes >= 0),
    digest TEXT NOT NULL DEFAULT '',
    observed_at TIMESTAMPTZ NOT NULL,
    UNIQUE (provider_id, backend_ref),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

-- Native import, recovery and normalization
CREATE TABLE native_import_candidates (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    inventory_id TEXT NOT NULL REFERENCES backend_inventory(id) ON DELETE RESTRICT,
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    host_id BIGINT NOT NULL,
    domain_uuid TEXT NOT NULL CHECK (domain_uuid <> ''),
    configuration_digest TEXT NOT NULL CHECK (
        length(configuration_digest) = 71 AND substr(configuration_digest, 1, 7) = 'sha256:'
    ),
    live_configuration_digest TEXT NOT NULL DEFAULT '' CHECK (
        live_configuration_digest = '' OR
        length(live_configuration_digest) = 71 AND substr(live_configuration_digest, 1, 7) = 'sha256:'
    ),
    artifact_set_digest TEXT NOT NULL CHECK (
        length(artifact_set_digest) = 71 AND substr(artifact_set_digest, 1, 7) = 'sha256:'
    ),
    observed_json JSONB NOT NULL CHECK (octet_length(observed_json::text) <= 1048576),
    state TEXT NOT NULL CHECK (state IN ('prepared', 'adopting', 'adopted', 'expired', 'rejected')),
    operation_id TEXT UNIQUE REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK (expires_at > created_at),
    CHECK ((state = 'prepared' OR state = 'expired') = (operation_id IS NULL)),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE INDEX idx_native_import_candidates_host
    ON native_import_candidates(host_id, state, expires_at, id);

CREATE UNIQUE INDEX idx_native_import_candidates_current
    ON native_import_candidates(inventory_id, configuration_digest)
    WHERE state IN ('prepared', 'adopting');

CREATE FUNCTION enforce_native_import_candidates_transition() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.id <> NEW.id
    OR OLD.inventory_id <> NEW.inventory_id
    OR OLD.provider_id <> NEW.provider_id
    OR OLD.host_id <> NEW.host_id
    OR OLD.domain_uuid <> NEW.domain_uuid
    OR OLD.configuration_digest <> NEW.configuration_digest
    OR OLD.live_configuration_digest <> NEW.live_configuration_digest
    OR OLD.artifact_set_digest <> NEW.artifact_set_digest
    OR OLD.observed_json <> NEW.observed_json
    OR OLD.created_at <> NEW.created_at
    OR OLD.expires_at <> NEW.expires_at
    OR OLD.state IN ('adopted', 'expired', 'rejected')
    OR (OLD.state = 'prepared' AND NEW.state NOT IN ('prepared', 'adopting', 'expired'))
    OR (OLD.state = 'adopting' AND NEW.state NOT IN ('adopting', 'adopted', 'rejected'))
    OR (OLD.state = 'adopting' AND NEW.operation_id IS DISTINCT FROM OLD.operation_id) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'invalid Native import candidate transition';
    END IF;
    IF NEW.state = 'rejected' AND NOT EXISTS (
        SELECT 1 FROM binding_intents intent
        WHERE intent.operation_id = NEW.operation_id AND intent.state = 'released'
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'Native import claim has not been released';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER native_import_candidates_transition
BEFORE UPDATE ON native_import_candidates
FOR EACH ROW EXECUTE FUNCTION enforce_native_import_candidates_transition();

CREATE TRIGGER native_import_candidates_immutable_delete
BEFORE DELETE ON native_import_candidates
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Native import candidate history is immutable');

CREATE TABLE native_provider_artifacts (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    source_operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    configuration_digest TEXT NOT NULL CHECK (
        length(configuration_digest) = 71 AND substr(configuration_digest, 1, 7) = 'sha256:'
    ),
    artifact_set_digest TEXT NOT NULL CHECK (
        length(artifact_set_digest) = 71 AND substr(artifact_set_digest, 1, 7) = 'sha256:'
    ),
    kind TEXT NOT NULL CHECK (kind IN ('domain', 'nwfilter')),
    name TEXT NOT NULL CHECK (name <> '' AND length(name) <= 256),
    dependencies_json JSONB NOT NULL CHECK (
        jsonb_typeof(dependencies_json) = 'array'
    ),
    media_type TEXT NOT NULL CHECK (
        (kind = 'domain' AND media_type = 'application/vnd.libvirt.domain+xml') OR
        (kind = 'nwfilter' AND media_type = 'application/vnd.libvirt.nwfilter+xml')
    ),
    format_version BIGINT NOT NULL CHECK (format_version = 1),
    digest TEXT NOT NULL CHECK (
        length(digest) = 71 AND substr(digest, 1, 7) = 'sha256:'
    ),
    plaintext_size BIGINT NOT NULL CHECK (
        plaintext_size > 0 AND
        (kind = 'domain' AND plaintext_size <= 4194304 OR
         kind = 'nwfilter' AND plaintext_size <= 524288)
    ),
    ciphertext BYTEA NOT NULL
        CHECK (octet_length(ciphertext) > plaintext_size AND octet_length(ciphertext) <= 4194400),
    cipher_version BIGINT NOT NULL CHECK (cipher_version > 0),
    key_version BIGINT NOT NULL CHECK (key_version > 0),
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE (source_operation_id, kind, name),
    UNIQUE (server_id, binding_generation, artifact_set_digest, kind, name)
);

CREATE INDEX idx_native_provider_artifacts_server
    ON native_provider_artifacts(server_id, binding_generation, created_at, id);

CREATE FUNCTION enforce_native_provider_artifacts_rotation_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT (
        OLD.id = NEW.id
        AND OLD.server_id = NEW.server_id
        AND OLD.binding_generation = NEW.binding_generation
        AND OLD.source_operation_id = NEW.source_operation_id
        AND OLD.configuration_digest = NEW.configuration_digest
        AND OLD.artifact_set_digest = NEW.artifact_set_digest
        AND OLD.kind = NEW.kind
        AND OLD.name = NEW.name
        AND OLD.dependencies_json = NEW.dependencies_json
        AND OLD.media_type = NEW.media_type
        AND OLD.format_version = NEW.format_version
        AND OLD.digest = NEW.digest
        AND OLD.plaintext_size = NEW.plaintext_size
        AND OLD.created_at = NEW.created_at
        AND OLD.key_version <> NEW.key_version
        AND EXISTS (
            SELECT 1 FROM credential_key_rotations rotation
            WHERE rotation.outcome = 'pending' AND rotation.phase = 'staged'
              AND rotation.target_version = NEW.key_version
        )
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'Native Provider artifact content is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER native_provider_artifacts_rotation_only
BEFORE UPDATE ON native_provider_artifacts
FOR EACH ROW EXECUTE FUNCTION enforce_native_provider_artifacts_rotation_only();

CREATE TRIGGER native_provider_artifacts_immutable_delete
BEFORE DELETE ON native_provider_artifacts
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Native Provider artifact history is immutable');

CREATE TABLE native_recovery_bundles (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    source_operation_id TEXT NOT NULL UNIQUE REFERENCES operations(id) ON DELETE RESTRICT,
    source_config_revision_id TEXT NOT NULL,
    source_config_digest TEXT NOT NULL CHECK (
        length(source_config_digest) = 71 AND substr(source_config_digest, 1, 7) = 'sha256:'
    ),
    source_provider_digest TEXT NOT NULL CHECK (
        length(source_provider_digest) = 71 AND substr(source_provider_digest, 1, 7) = 'sha256:'
    ),
    artifact_set_digest TEXT NOT NULL CHECK (
        length(artifact_set_digest) = 71 AND substr(artifact_set_digest, 1, 7) = 'sha256:'
    ),
    archive_digest TEXT NOT NULL CHECK (
        length(archive_digest) = 71 AND substr(archive_digest, 1, 7) = 'sha256:'
    ),
    format_version BIGINT NOT NULL CHECK (format_version = 1),
    plaintext_size BIGINT NOT NULL CHECK (plaintext_size > 0 AND plaintext_size <= 12582912),
    ciphertext BYTEA NOT NULL CHECK (
        octet_length(ciphertext) > plaintext_size AND octet_length(ciphertext) <= 12583936
    ),
    cipher_version BIGINT NOT NULL CHECK (cipher_version > 0),
    key_version BIGINT NOT NULL CHECK (key_version > 0),
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE (server_id, binding_generation, id),
    FOREIGN KEY (server_id, source_config_revision_id)
        REFERENCES native_config_revisions(server_id, id) ON DELETE RESTRICT
);

CREATE INDEX idx_native_recovery_bundles_server
    ON native_recovery_bundles(server_id, binding_generation, created_at DESC, id DESC);

CREATE FUNCTION enforce_native_recovery_bundles_rotation_only() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NOT (
        OLD.id = NEW.id
        AND OLD.server_id = NEW.server_id
        AND OLD.binding_generation = NEW.binding_generation
        AND OLD.source_operation_id = NEW.source_operation_id
        AND OLD.source_config_revision_id = NEW.source_config_revision_id
        AND OLD.source_config_digest = NEW.source_config_digest
        AND OLD.source_provider_digest = NEW.source_provider_digest
        AND OLD.artifact_set_digest = NEW.artifact_set_digest
        AND OLD.archive_digest = NEW.archive_digest
        AND OLD.format_version = NEW.format_version
        AND OLD.plaintext_size = NEW.plaintext_size
        AND OLD.created_at = NEW.created_at
        AND OLD.key_version <> NEW.key_version
        AND EXISTS (
            SELECT 1 FROM credential_key_rotations rotation
            WHERE rotation.outcome = 'pending' AND rotation.phase = 'staged'
              AND rotation.target_version = NEW.key_version
        )
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'Native recovery bundle content is immutable';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER native_recovery_bundles_rotation_only
BEFORE UPDATE ON native_recovery_bundles
FOR EACH ROW EXECUTE FUNCTION enforce_native_recovery_bundles_rotation_only();

CREATE TRIGGER native_recovery_bundles_immutable_delete
BEFORE DELETE ON native_recovery_bundles
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Native recovery bundle history is immutable');

CREATE TABLE native_nic_security_policies (
    nic_id TEXT PRIMARY KEY REFERENCES server_nics(id) ON DELETE RESTRICT,
    server_id TEXT NOT NULL REFERENCES servers(id) ON DELETE RESTRICT,
    source_operation_id TEXT NOT NULL REFERENCES operations(id) ON DELETE RESTRICT,
    profile TEXT NOT NULL CHECK (profile = 'virtfusion-nwfilter/v1'),
    evidence_digest TEXT NOT NULL CHECK (
        length(evidence_digest) = 71 AND substr(evidence_digest, 1, 7) = 'sha256:'
    ),
    filter_ref_digest TEXT NOT NULL CHECK (
        length(filter_ref_digest) = 71 AND substr(filter_ref_digest, 1, 7) = 'sha256:'
    ),
    policy_json JSONB NOT NULL CHECK (
        jsonb_typeof(policy_json) = 'object' AND octet_length(policy_json::text) <= 131072
    ),
    binding_state TEXT NOT NULL CHECK (binding_state IN ('libvirt', 'nftables')),
    created_at TIMESTAMPTZ NOT NULL,
    normalized_at TIMESTAMPTZ,
    CHECK ((binding_state = 'nftables') = (normalized_at IS NOT NULL))
);

CREATE INDEX idx_native_nic_security_policies_server
    ON native_nic_security_policies(server_id, nic_id);

CREATE TRIGGER native_nic_security_policies_normalize_only
BEFORE UPDATE ON native_nic_security_policies
FOR EACH ROW
WHEN (
    OLD.nic_id <> NEW.nic_id
    OR OLD.server_id <> NEW.server_id
    OR OLD.source_operation_id <> NEW.source_operation_id
    OR OLD.profile <> NEW.profile
    OR OLD.evidence_digest <> NEW.evidence_digest
    OR OLD.filter_ref_digest <> NEW.filter_ref_digest
    OR OLD.policy_json <> NEW.policy_json
    OR OLD.created_at <> NEW.created_at
    OR NOT (
        (OLD.binding_state = 'libvirt' AND NEW.binding_state = 'nftables'
            AND OLD.normalized_at IS NULL AND NEW.normalized_at IS NOT NULL)
        OR (OLD.binding_state = 'nftables' AND NEW.binding_state = 'libvirt'
            AND OLD.normalized_at IS NOT NULL AND NEW.normalized_at IS NULL)
    )
)
EXECUTE FUNCTION reject_row_mutation('Native NIC security policy is immutable');

CREATE TRIGGER native_nic_security_policies_immutable_delete
BEFORE DELETE ON native_nic_security_policies
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Native NIC security policy history is immutable');

CREATE TABLE native_normalization_plans (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    server_id TEXT NOT NULL,
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    binding_generation BIGINT NOT NULL CHECK (binding_generation > 0),
    base_revision_id TEXT NOT NULL,
    base_config_digest TEXT NOT NULL CHECK (
        length(base_config_digest) = 71 AND substr(base_config_digest, 1, 7) = 'sha256:'
    ),
    base_provider_digest TEXT NOT NULL CHECK (
        length(base_provider_digest) = 71 AND substr(base_provider_digest, 1, 7) = 'sha256:'
    ),
    host_capability_digest TEXT NOT NULL CHECK (
        length(host_capability_digest) = 71 AND substr(host_capability_digest, 1, 7) = 'sha256:'
    ),
    content_json JSONB NOT NULL CHECK (octet_length(content_json::text) <= 2097152),
    plan_digest TEXT NOT NULL CHECK (
        length(plan_digest) = 71 AND substr(plan_digest, 1, 7) = 'sha256:'
    ),
    state TEXT NOT NULL CHECK (state IN ('prepared', 'submitted', 'applied', 'expired')),
    operation_id TEXT UNIQUE REFERENCES operations(id) ON DELETE RESTRICT,
    created_at TIMESTAMPTZ NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    created_by TEXT NOT NULL CHECK (created_by <> ''),
    updated_at TIMESTAMPTZ NOT NULL,
    CHECK (expires_at > created_at),
    CHECK ((state IN ('prepared', 'expired')) = (operation_id IS NULL)),
    FOREIGN KEY (server_id, binding_generation)
        REFERENCES server_bindings(server_id, generation) ON DELETE RESTRICT,
    FOREIGN KEY (server_id, base_revision_id)
        REFERENCES native_config_revisions(server_id, id) ON DELETE RESTRICT
);

CREATE UNIQUE INDEX idx_native_normalization_plans_current
    ON native_normalization_plans(server_id)
    WHERE state = 'prepared';

CREATE INDEX idx_native_normalization_plans_server
    ON native_normalization_plans(server_id, created_at DESC, id DESC);

CREATE TRIGGER native_normalization_plans_transition
BEFORE UPDATE ON native_normalization_plans
FOR EACH ROW
WHEN (
    OLD.id <> NEW.id
    OR OLD.server_id <> NEW.server_id
    OR OLD.host_id <> NEW.host_id
    OR OLD.binding_generation <> NEW.binding_generation
    OR OLD.base_revision_id <> NEW.base_revision_id
    OR OLD.base_config_digest <> NEW.base_config_digest
    OR OLD.base_provider_digest <> NEW.base_provider_digest
    OR OLD.host_capability_digest <> NEW.host_capability_digest
    OR OLD.content_json <> NEW.content_json
    OR OLD.plan_digest <> NEW.plan_digest
    OR OLD.created_at <> NEW.created_at
    OR OLD.expires_at <> NEW.expires_at
    OR OLD.created_by <> NEW.created_by
    OR OLD.state IN ('applied', 'expired')
    OR (OLD.state = 'prepared' AND NEW.state NOT IN ('prepared', 'submitted', 'expired'))
    OR (OLD.state = 'submitted' AND NEW.state NOT IN ('submitted', 'applied'))
)
EXECUTE FUNCTION reject_row_mutation('invalid Native normalization plan transition');

CREATE TRIGGER native_normalization_plans_immutable_delete
BEFORE DELETE ON native_normalization_plans
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Native normalization plan history is immutable');

CREATE TABLE native_normalization_volumes (
    plan_id TEXT NOT NULL REFERENCES native_normalization_plans(id) ON DELETE RESTRICT,
    volume_id TEXT NOT NULL REFERENCES volumes(id) ON DELETE RESTRICT,
    location_id TEXT NOT NULL REFERENCES storage_locations(id) ON DELETE RESTRICT,
    source_object_path TEXT NOT NULL CHECK (source_object_path <> ''),
    source_format TEXT NOT NULL CHECK (source_format IN ('qcow2', 'raw')),
    target_object_path TEXT NOT NULL CHECK (target_object_path <> ''),
    target_format TEXT NOT NULL CHECK (target_format IN ('qcow2', 'raw')),
    virtual_bytes BIGINT NOT NULL CHECK (virtual_bytes >= 0),
    manifest_digest TEXT NOT NULL CHECK (
        length(manifest_digest) = 71 AND substr(manifest_digest, 1, 7) = 'sha256:'
    ),
    PRIMARY KEY (plan_id, volume_id),
    CHECK (source_object_path <> target_object_path),
    CHECK (source_format <> target_format),
    UNIQUE (plan_id, location_id, target_object_path)
);

CREATE TRIGGER native_normalization_volumes_immutable
BEFORE UPDATE OR DELETE ON native_normalization_volumes
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Native normalization Volume manifest is immutable');

-- Volume changes during restore, migration and normalization
CREATE FUNCTION enforce_volumes_transition() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.lifecycle = 'active' AND NEW.lifecycle = 'active'
       AND OLD.storage_pool_id IS NOT NULL AND NEW.storage_pool_id IS NOT NULL
       AND (to_jsonb(OLD) - ARRAY['storage_pool_id', 'backend_object_id', 'size_bytes', 'updated_at']) =
           (to_jsonb(NEW) - ARRAY['storage_pool_id', 'backend_object_id', 'size_bytes', 'updated_at'])
       AND EXISTS (
           SELECT 1 FROM operation_dispatches dispatch
           JOIN operations operation ON operation.id = dispatch.operation_id
           CROSS JOIN LATERAL jsonb_array_elements(dispatch.payload_json->'volumes') target
           CROSS JOIN LATERAL jsonb_array_elements(dispatch.node_result_json->'volumes') result
           WHERE dispatch.method = 'backup.restore' AND dispatch.state = 'acknowledged'
             AND dispatch.node_state = 'succeeded' AND operation.state IN ('running', 'uncertain')
             AND dispatch.payload_json->'current_target'->>'server_id' = OLD.server_id
             AND operation.binding_generation = OLD.binding_generation
             AND target->>'volume_id' = OLD.id AND target->>'object_id' = OLD.backend_object_id
             AND target->'storage'->>'storage_pool_id' = NEW.storage_pool_id
             AND (target->>'size_bytes')::bigint = NEW.size_bytes
             AND result->>'volume_id' = OLD.id AND result->>'object_id' = NEW.backend_object_id
       ) THEN
        RETURN NEW;
    END IF;
    IF OLD.lifecycle = 'active' AND NEW.lifecycle = 'active'
       AND OLD.storage_location_id IS NOT NULL
       AND (to_jsonb(OLD) - ARRAY['size_bytes', 'updated_at']) =
           (to_jsonb(NEW) - ARRAY['size_bytes', 'updated_at'])
       AND EXISTS (
           SELECT 1 FROM operation_dispatches dispatch
           JOIN operations operation ON operation.id = dispatch.operation_id
           CROSS JOIN LATERAL jsonb_array_elements(dispatch.payload_json->'volumes') target
           CROSS JOIN LATERAL jsonb_array_elements(dispatch.node_result_json->'volumes') result
           WHERE dispatch.method = 'backup.restore' AND dispatch.state = 'acknowledged'
             AND dispatch.node_state = 'succeeded' AND operation.state IN ('running', 'uncertain')
             AND dispatch.payload_json->'current_target'->>'server_id' = OLD.server_id
             AND operation.binding_generation = OLD.binding_generation
             AND target->>'volume_id' = OLD.id AND target->>'object_id' = OLD.object_path
             AND target->'storage'->>'storage_location_id' = OLD.storage_location_id
             AND (target->>'size_bytes')::bigint = NEW.size_bytes
             AND result->>'volume_id' = OLD.id AND result->>'object_id' = OLD.object_path
       ) THEN
        RETURN NEW;
    END IF;
    IF OLD.id <> NEW.id
    OR OLD.server_id <> NEW.server_id
    OR (OLD.storage_pool_id IS DISTINCT FROM NEW.storage_pool_id AND NOT EXISTS (
        SELECT 1
        FROM pve_placement_volumes mapping
        JOIN binding_intents intent ON intent.operation_id = mapping.operation_id
        WHERE mapping.volume_id = OLD.id
          AND mapping.source_pool_id = OLD.storage_pool_id
          AND mapping.target_pool_id = NEW.storage_pool_id
          AND intent.server_id = OLD.server_id
          AND intent.generation = NEW.binding_generation
          AND intent.state IN ('reserved', 'uncertain')
    ))
    OR (OLD.storage_location_id IS DISTINCT FROM NEW.storage_location_id AND NOT EXISTS (
        SELECT 1
        FROM live_migration_volume_targets target
        JOIN live_migration_sessions session ON session.id = target.session_id
        WHERE target.volume_id = OLD.id
          AND target.source_location_id = OLD.storage_location_id
          AND target.source_object_path = OLD.object_path
          AND target.destination_location_id = NEW.storage_location_id
          AND target.destination_object_path = NEW.object_path
          AND session.server_id = OLD.server_id
          AND session.source_generation = OLD.binding_generation
          AND session.destination_generation = NEW.binding_generation
          AND session.state = 'binding_switching'
    ))
    OR OLD.source_kind <> NEW.source_kind
    OR OLD.ownership_marker <> NEW.ownership_marker
    OR ((OLD.format <> NEW.format OR OLD.object_path <> NEW.object_path) AND NOT EXISTS (
        SELECT 1
        FROM native_normalization_volumes conversion
        JOIN native_normalization_plans plan ON plan.id = conversion.plan_id
        JOIN operation_dispatches dispatch ON dispatch.operation_id = plan.operation_id
        WHERE conversion.volume_id = OLD.id
          AND conversion.location_id = OLD.storage_location_id
          AND conversion.source_object_path = OLD.object_path
          AND conversion.source_format = OLD.format
          AND conversion.target_object_path = NEW.object_path
          AND conversion.target_format = NEW.format
          AND plan.server_id = OLD.server_id
          AND plan.binding_generation = OLD.binding_generation
          AND plan.state = 'submitted'
          AND dispatch.method = 'server.normalize'
          AND dispatch.state = 'acknowledged'
          AND dispatch.node_state = 'succeeded'
    ))
    OR OLD.role <> NEW.role
    OR OLD.device_index <> NEW.device_index
    OR OLD.operation_id <> NEW.operation_id
    OR OLD.created_at <> NEW.created_at
    OR NEW.size_bytes < OLD.size_bytes
    OR (OLD.lifecycle = 'reserved' AND NEW.lifecycle NOT IN ('reserved', 'active', 'released', 'uncertain'))
    OR (OLD.lifecycle = 'active' AND NEW.lifecycle NOT IN ('active', 'detached', 'uncertain', 'deleted'))
    OR (OLD.lifecycle = 'detached' AND NEW.lifecycle NOT IN ('detached', 'active', 'uncertain', 'deleted'))
    OR (OLD.lifecycle = 'uncertain' AND NEW.lifecycle NOT IN ('uncertain', 'active', 'detached', 'deleted'))
    OR (OLD.lifecycle NOT IN ('reserved', 'released') AND OLD.backend_object_id <> NEW.backend_object_id)
    OR (OLD.lifecycle NOT IN ('reserved', 'released')
        AND OLD.binding_generation <> NEW.binding_generation
        AND NOT (
            OLD.lifecycle IN ('active', 'detached')
            AND NEW.lifecycle = OLD.lifecycle
            AND NEW.binding_generation = OLD.binding_generation + 1
        )) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'invalid Volume transition';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER volumes_deleted_immutable
BEFORE UPDATE ON volumes
FOR EACH ROW
WHEN (OLD.lifecycle = 'deleted')
EXECUTE FUNCTION reject_row_mutation('invalid Volume transition');

-- Allocation, backing chains and bitmaps are observations. Only changes to
-- the volume contract require restore, migration or normalization evidence.
CREATE TRIGGER volumes_transition
BEFORE UPDATE OF id, server_id, storage_pool_id, storage_location_id, binding_generation,
    backend_object_id, object_path, source_kind, ownership_marker, format, role, device_index,
    size_bytes, lifecycle, operation_id, created_at ON volumes
FOR EACH ROW EXECUTE FUNCTION enforce_volumes_transition();

-- Scheduler and node jobs
CREATE TABLE scheduler_watermarks (
    domain TEXT PRIMARY KEY CHECK (domain IN ('metrics', 'usage_cycle', 'backup_policy', 'retention')),
    next_run_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE node_schedule_revisions (
    revision BIGSERIAL PRIMARY KEY,
    schedule_id TEXT NOT NULL,
    server_id TEXT NOT NULL REFERENCES servers(id),
    host_id BIGINT NOT NULL REFERENCES hosts(id),
    installation_id TEXT NOT NULL,
    source_revision BIGINT NOT NULL DEFAULT 0,
    source_policy TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL,
    method TEXT NOT NULL,
    anchor_at TIMESTAMPTZ NOT NULL,
    interval_seconds BIGINT NOT NULL CHECK (interval_seconds BETWEEN 0 AND 31622400),
    payload_json JSONB NOT NULL,
    full_after TIMESTAMPTZ,
    retired_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX node_schedule_revisions_current
    ON node_schedule_revisions(schedule_id, revision DESC);

CREATE INDEX node_schedule_revisions_host
    ON node_schedule_revisions(host_id, installation_id, revision);

CREATE INDEX node_schedule_revisions_baseline
    ON node_schedule_revisions((payload_json ->> 'base_backup_id'))
    WHERE enabled AND retired_at IS NULL;

CREATE TABLE node_schedule_hosts (
    host_id BIGINT PRIMARY KEY REFERENCES hosts(id),
    installation_id TEXT NOT NULL,
    applied_generation BIGINT NOT NULL CHECK (applied_generation > 0),
    applied_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE node_schedule_occurrences (
    operation_id TEXT PRIMARY KEY REFERENCES operations(id),
    revision BIGINT NOT NULL REFERENCES node_schedule_revisions(revision),
    scheduled_at TIMESTAMPTZ NOT NULL,
    node_digest TEXT NOT NULL,
    node_intent JSONB NOT NULL,
    UNIQUE (revision, scheduled_at)
);

-- Maintenance and notices
CREATE TABLE maintenances (
    id TEXT PRIMARY KEY,
    revision BIGINT NOT NULL CHECK (revision > 0),
    state TEXT NOT NULL CHECK (state IN ('draft', 'published', 'in_progress', 'completed', 'cancelled')),
    spec_json JSONB NOT NULL CHECK (jsonb_typeof(spec_json) = 'object'),
    created_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    checked_at TIMESTAMPTZ NOT NULL,
    started_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    CHECK ((state IN ('completed', 'cancelled')) = (finished_at IS NOT NULL)),
    CHECK (state <> 'in_progress' OR started_at IS NOT NULL)
);

CREATE INDEX idx_maintenances_check
    ON maintenances(checked_at, id)
    WHERE state IN ('published', 'in_progress');

CREATE TABLE maintenance_revisions (
    maintenance_id TEXT NOT NULL REFERENCES maintenances(id),
    revision BIGINT NOT NULL,
    snapshot_json JSONB NOT NULL,
    PRIMARY KEY (maintenance_id, revision)
);

CREATE TRIGGER maintenance_revisions_immutable
BEFORE UPDATE OR DELETE ON maintenance_revisions
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('Maintenance revision is immutable');

CREATE TABLE maintenance_affected (
    maintenance_id TEXT NOT NULL REFERENCES maintenances(id),
    server_id TEXT NOT NULL REFERENCES servers(id),
    owner_id TEXT NOT NULL REFERENCES users(id),
    PRIMARY KEY (maintenance_id, server_id)
);

CREATE INDEX idx_maintenance_affected_server
    ON maintenance_affected(server_id, maintenance_id);

CREATE TABLE maintenance_notifications (
    id TEXT PRIMARY KEY,
    maintenance_id TEXT NOT NULL REFERENCES maintenances(id),
    revision BIGINT NOT NULL,
    user_id TEXT NOT NULL REFERENCES users(id),
    event_id TEXT NOT NULL UNIQUE,
    kind TEXT NOT NULL,
    server_ids_json JSONB NOT NULL CHECK (jsonb_typeof(server_ids_json) = 'array'),
    created_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_maintenance_notifications_recipient
    ON maintenance_notifications(maintenance_id, user_id, created_at, id);

CREATE TABLE notice_recipients (
    maintenance_id TEXT NOT NULL REFERENCES maintenances(id),
    server_id TEXT NOT NULL REFERENCES servers(id),
    owner_id TEXT NOT NULL REFERENCES users(id),
    PRIMARY KEY (maintenance_id, server_id)
);

-- The published abuse audience follows the original (server, owner) pair.
-- Drafts and dynamic notices use either explicit server IDs or current placement.
CREATE FUNCTION notice_audience(scope JSONB, frozen_id TEXT DEFAULT NULL)
RETURNS TABLE(server_id TEXT, owner_id TEXT)
LANGUAGE SQL STABLE AS $$
    SELECT a.server_id, a.owner_id
    FROM (
        SELECT r.server_id, r.owner_id
        FROM notice_recipients r WHERE r.maintenance_id = frozen_id
        UNION ALL
        SELECT id, NULL FROM jsonb_array_elements_text(scope->'server_ids') AS ids(id)
        WHERE frozen_id IS NULL
        UNION ALL
        SELECT b.server_id, NULL
        FROM jsonb_array_elements_text(scope->'host_ids') AS hosts(id)
        JOIN server_bindings b ON b.host_id = hosts.id::bigint AND b.unbound_at IS NULL
        WHERE frozen_id IS NULL
    ) selected
    JOIN server_assignments a ON a.server_id = selected.server_id
        AND (selected.owner_id IS NULL OR a.owner_id = selected.owner_id)
    JOIN servers s ON s.id = a.server_id AND s.lifecycle <> 'deleted'
    WHERE a.effective_from <= now() AND (a.effective_until IS NULL OR a.effective_until > now())
$$;

-- Release trust and updates
CREATE TABLE release_trust_records (
    sequence BIGINT PRIMARY KEY CHECK (sequence > 0),
    public_key BYTEA NOT NULL CHECK (octet_length(public_key) = 32),
    signed_by_sequence BIGINT REFERENCES release_trust_records(sequence) ON DELETE RESTRICT,
    signature BYTEA,
    activated_at TIMESTAMPTZ NOT NULL,
    CHECK ((signed_by_sequence IS NULL) = (signature IS NULL))
);

CREATE TRIGGER release_trust_records_immutable
BEFORE UPDATE OR DELETE ON release_trust_records
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('release trust record is immutable');

CREATE TABLE releases (
    product_version TEXT PRIMARY KEY CHECK (product_version <> ''),
    schema_version BIGINT NOT NULL CHECK (schema_version >= 0),
    manifest BYTEA NOT NULL CHECK (octet_length(manifest) > 0),
    manifest_digest TEXT NOT NULL UNIQUE CHECK (manifest_digest <> ''),
    signature BYTEA NOT NULL CHECK (octet_length(signature) = 64),
    signing_key_sequence BIGINT NOT NULL REFERENCES release_trust_records(sequence) ON DELETE RESTRICT,
    imported_at TIMESTAMPTZ NOT NULL
);

-- Build metadata does not distinguish releases with the same SemVer precedence.
CREATE UNIQUE INDEX releases_precedence ON releases (split_part(product_version, '+', 1));

CREATE TRIGGER releases_immutable
BEFORE UPDATE OR DELETE ON releases
FOR EACH ROW EXECUTE FUNCTION reject_row_mutation('release is immutable');

CREATE TABLE update_transactions (
    id TEXT PRIMARY KEY CHECK (id <> ''),
    candidate_version TEXT NOT NULL REFERENCES releases(product_version) ON DELETE RESTRICT,
    candidate_digest TEXT NOT NULL CHECK (candidate_digest <> ''),
    previous_version TEXT NOT NULL REFERENCES releases(product_version) ON DELETE RESTRICT,
    phase TEXT NOT NULL
        CHECK (phase IN (
            'preflight', 'draining', 'panel_staging', 'schema_migration',
            'committing', 'complete', 'update_incomplete'
        )),
    resume_phase TEXT NOT NULL DEFAULT ''
        CHECK (resume_phase IN ('', 'preflight', 'draining', 'panel_staging', 'schema_migration', 'committing')),
    outcome TEXT NOT NULL DEFAULT 'pending' CHECK (outcome IN ('pending', 'committed', 'aborted')),
    actor_kind TEXT NOT NULL CHECK (actor_kind IN ('user', 'api_token')),
    actor_id TEXT NOT NULL CHECK (actor_id <> ''),
    actor_role TEXT NOT NULL CHECK (actor_role = 'administrator'),
    started_at TIMESTAMPTZ NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL,
    finished_at TIMESTAMPTZ,
    CHECK ((phase = 'complete') = (finished_at IS NOT NULL)),
    CHECK ((phase = 'complete') = (outcome <> 'pending')),
    CHECK ((phase = 'update_incomplete') = (resume_phase <> ''))
);

CREATE UNIQUE INDEX idx_update_transactions_active
    ON update_transactions((1))
    WHERE phase NOT IN ('complete');

CREATE TABLE update_hosts (
    update_id TEXT NOT NULL REFERENCES update_transactions(id) ON DELETE RESTRICT,
    host_id BIGINT NOT NULL REFERENCES hosts(id) ON DELETE RESTRICT,
    old_digest TEXT NOT NULL CHECK (old_digest <> ''),
    state TEXT NOT NULL CHECK (state IN ('queued', 'running', 'succeeded', 'failed', 'skipped')),
    attempt_count BIGINT NOT NULL DEFAULT 0 CHECK (attempt_count BETWEEN 0 AND 3),
    next_attempt_at TIMESTAMPTZ NOT NULL,
    last_attempt_at TIMESTAMPTZ,
    finished_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    CHECK ((state IN ('succeeded', 'failed', 'skipped')) = (finished_at IS NOT NULL)),
    CHECK (state <> 'running' OR last_attempt_at IS NOT NULL),
    PRIMARY KEY (update_id, host_id)
);

CREATE INDEX idx_update_hosts_due
    ON update_hosts(next_attempt_at, update_id, host_id)
    WHERE state = 'queued';

-- VirtFusion integration
CREATE TABLE vf_user_relations (
    user_id TEXT PRIMARY KEY REFERENCES users(id),
    external_id BIGINT UNIQUE CHECK (external_id > 0),
    relation_string TEXT UNIQUE CHECK (length(relation_string) BETWEEN 1 AND 255),
    CHECK (num_nonnulls(external_id, relation_string) = 1)
);

CREATE TABLE vf_login_tickets (
    digest BYTEA PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES vf_user_relations(user_id),
    server_id TEXT NOT NULL REFERENCES servers(id),
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX vf_login_ticket_expiry
    ON vf_login_tickets(expires_at);

CREATE TABLE vf_services (
    service_ref TEXT PRIMARY KEY CHECK (service_ref <> ''),
    server_id TEXT NOT NULL UNIQUE REFERENCES servers(id),
    request_json JSONB NOT NULL CHECK (jsonb_typeof(request_json) = 'object')
);

CREATE TABLE vf_offers (
    package_id BIGINT NOT NULL CHECK (package_id > 0),
    hypervisor_group_id BIGINT NOT NULL CHECK (hypervisor_group_id > 0),
    options JSONB NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(options) = 'object'),
    plan_revision_id TEXT NOT NULL REFERENCES plan_revisions(id),
    host_id BIGINT NOT NULL REFERENCES hosts(id),
    profile_revision_id TEXT NOT NULL REFERENCES provisioning_profile_revisions(id),
    PRIMARY KEY(package_id, hypervisor_group_id, options)
);

-- Metrics
CREATE TABLE metric_samples (
    id BIGINT GENERATED BY DEFAULT AS IDENTITY,
    provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE RESTRICT,
    host_id BIGINT NOT NULL,
    server_id TEXT REFERENCES servers(id) ON DELETE RESTRICT,
    observed_at TIMESTAMPTZ NOT NULL,
    cpu_basis_points BIGINT NOT NULL CHECK (cpu_basis_points BETWEEN 0 AND 10000),
    memory_used_bytes BIGINT NOT NULL CHECK (memory_used_bytes >= 0),
    disk_used_bytes BIGINT NOT NULL CHECK (disk_used_bytes >= 0),
    disk_read_bytes_per_second BIGINT NOT NULL CHECK (disk_read_bytes_per_second >= 0),
    disk_write_bytes_per_second BIGINT NOT NULL CHECK (disk_write_bytes_per_second >= 0),
    disk_read_operations_per_second BIGINT NOT NULL CHECK (disk_read_operations_per_second >= 0),
    disk_write_operations_per_second BIGINT NOT NULL CHECK (disk_write_operations_per_second >= 0),
    rx_bits_per_second BIGINT NOT NULL CHECK (rx_bits_per_second >= 0),
    tx_bits_per_second BIGINT NOT NULL CHECK (tx_bits_per_second >= 0),
    PRIMARY KEY (id, observed_at),
    FOREIGN KEY (host_id, provider_id) REFERENCES hosts(id, provider_id) ON DELETE RESTRICT
);

CREATE INDEX idx_metric_samples_query
    ON metric_samples(server_id, observed_at DESC, id DESC);

CREATE INDEX idx_metric_samples_host_query
    ON metric_samples(host_id, observed_at DESC, id DESC)
    WHERE server_id IS NULL;

CREATE UNIQUE INDEX uq_metric_samples_observation
    ON metric_samples(provider_id, host_id, COALESCE(server_id, ''), observed_at);

-- Resource removal and ownership
-- Reserved destinations and retained migration sources both count as host usage.
CREATE VIEW host_server_usage AS
SELECT host_id, server_id FROM server_bindings WHERE unbound_at IS NULL
UNION
SELECT host_id, server_id FROM resource_reservations WHERE state <> 'released'
UNION
SELECT host_id, server_id FROM binding_intents WHERE state IN ('reserved', 'uncertain')
UNION
SELECT source_host_id AS host_id, server_id FROM migration_retentions;

CREATE FUNCTION enforce_provider_remove_blocked() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.state = 'removed' AND (
        EXISTS (SELECT 1 FROM hosts WHERE provider_id = OLD.id AND lifecycle <> 'removed')
        OR EXISTS (SELECT 1 FROM host_server_usage usage
            JOIN hosts host ON host.id = usage.host_id WHERE host.provider_id = OLD.id)
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'provider still has hosts or instances';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER provider_remove_blocked
BEFORE UPDATE OF state ON providers
FOR EACH ROW EXECUTE FUNCTION enforce_provider_remove_blocked();

CREATE FUNCTION enforce_host_remove_blocked() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.lifecycle = 'removed' AND EXISTS (
        SELECT 1 FROM host_server_usage WHERE host_id = OLD.id
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'host still has instances';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER host_remove_blocked
BEFORE UPDATE OF lifecycle ON hosts
FOR EACH ROW EXECUTE FUNCTION enforce_host_remove_blocked();

CREATE FUNCTION enforce_user_close_blocked() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.lifecycle = 'closed' AND (
        EXISTS (SELECT 1 FROM server_assignments assignment
            JOIN servers server ON server.id = assignment.server_id
            WHERE assignment.owner_id = OLD.id AND assignment.cancelled_at IS NULL
              AND (assignment.effective_until IS NULL OR assignment.effective_until > CURRENT_TIMESTAMP)
              AND server.lifecycle <> 'deleted')
        OR EXISTS (SELECT 1 FROM usage_cycles WHERE owner_id = OLD.id AND state <> 'finalized')
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'user close is blocked by current ownership or unsettled usage';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER user_close_blocked
BEFORE UPDATE OF lifecycle ON users
FOR EACH ROW EXECUTE FUNCTION enforce_user_close_blocked();

CREATE FUNCTION enforce_server_delete_blocked() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.lifecycle = 'deleted' AND (
        EXISTS (SELECT 1 FROM server_bindings WHERE server_id = OLD.id AND unbound_at IS NULL)
        OR EXISTS (SELECT 1 FROM server_nics WHERE server_id = OLD.id AND lifecycle <> 'released')
        OR EXISTS (SELECT 1 FROM volumes WHERE server_id = OLD.id AND lifecycle NOT IN ('released', 'deleted'))
    ) THEN
        RAISE EXCEPTION USING ERRCODE = '23514', MESSAGE = 'server deletion is blocked by current resources';
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER server_delete_blocked
BEFORE UPDATE OF lifecycle ON servers
FOR EACH ROW EXECUTE FUNCTION enforce_server_delete_blocked();

-- TimescaleDB storage, rollups and retention

SELECT create_hypertable('metric_samples', by_range('observed_at', INTERVAL '1 hour'));
ALTER TABLE metric_samples SET (
    timescaledb.enable_columnstore = TRUE,
    timescaledb.segmentby = 'provider_id,host_id,server_id',
    timescaledb.orderby = 'observed_at DESC,id DESC'
);
CALL add_columnstore_policy('metric_samples', after => INTERVAL '6 hours');
SELECT add_retention_policy('metric_samples', INTERVAL '24 hours');

-- Usage chunks can expire only after the Panel verifies the corresponding rollups.
SELECT create_hypertable('usage_records', by_range('observed_at', INTERVAL '1 hour'));
CREATE INDEX idx_usage_records_stream
    ON usage_records(host_id, installation_id, sequence, observed_at);
ALTER TABLE usage_records SET (
    timescaledb.enable_columnstore = TRUE,
    timescaledb.segmentby = 'host_id,installation_id,source_id',
    timescaledb.orderby = 'observed_at DESC,sequence DESC'
);
CALL add_columnstore_policy('usage_records', after => INTERVAL '2 days');

-- The runtime role may drop usage chunks only through this fixed target.
CREATE FUNCTION drop_usage_chunks_before(watermark TIMESTAMPTZ) RETURNS SETOF TEXT
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = pg_catalog, public
AS $$
BEGIN
    IF watermark IS NULL THEN
        RAISE EXCEPTION USING ERRCODE = '22004', MESSAGE = 'usage retention watermark is required';
    END IF;
    RETURN QUERY
    SELECT chunk::TEXT
    FROM public.drop_chunks('public.usage_records'::regclass, older_than => watermark) AS chunk;
END;
$$;
REVOKE ALL ON FUNCTION drop_usage_chunks_before(TIMESTAMPTZ) FROM PUBLIC;

CREATE MATERIALIZED VIEW metric_hourly
WITH (timescaledb.continuous) AS
SELECT
    CASE WHEN server_id IS NULL THEN 'host'::text ELSE 'server'::text END AS scope_kind,
    COALESCE(server_id, host_id::text) AS scope_id,
    time_bucket(INTERVAL '1 hour', observed_at) AS bucket_at,
    count(*)::bigint AS sample_count,
    sum(cpu_basis_points)::numeric AS cpu_sum,
    sum(memory_used_bytes)::numeric AS memory_sum,
    sum(disk_used_bytes)::numeric AS disk_sum,
    sum(disk_read_bytes_per_second)::numeric AS disk_read_sum,
    sum(disk_write_bytes_per_second)::numeric AS disk_write_sum,
    sum(disk_read_operations_per_second)::numeric AS disk_read_ops_sum,
    sum(disk_write_operations_per_second)::numeric AS disk_write_ops_sum,
    sum(rx_bits_per_second)::numeric AS rx_sum,
    sum(tx_bits_per_second)::numeric AS tx_sum,
    max(cpu_basis_points)::bigint AS cpu_max,
    max(memory_used_bytes)::bigint AS memory_max,
    max(disk_used_bytes)::bigint AS disk_max,
    max(disk_read_bytes_per_second)::bigint AS disk_read_max,
    max(disk_write_bytes_per_second)::bigint AS disk_write_max,
    max(disk_read_operations_per_second)::bigint AS disk_read_ops_max,
    max(disk_write_operations_per_second)::bigint AS disk_write_ops_max,
    max(rx_bits_per_second)::bigint AS rx_max,
    max(tx_bits_per_second)::bigint AS tx_max
FROM metric_samples
GROUP BY 1, 2, 3
WITH NO DATA;

CREATE MATERIALIZED VIEW metric_daily
WITH (timescaledb.continuous) AS
SELECT
    scope_kind,
    scope_id,
    time_bucket(INTERVAL '1 day', bucket_at) AS bucket_at,
    sum(sample_count)::bigint AS sample_count,
    sum(cpu_sum)::numeric AS cpu_sum,
    sum(memory_sum)::numeric AS memory_sum,
    sum(disk_sum)::numeric AS disk_sum,
    sum(disk_read_sum)::numeric AS disk_read_sum,
    sum(disk_write_sum)::numeric AS disk_write_sum,
    sum(disk_read_ops_sum)::numeric AS disk_read_ops_sum,
    sum(disk_write_ops_sum)::numeric AS disk_write_ops_sum,
    sum(rx_sum)::numeric AS rx_sum,
    sum(tx_sum)::numeric AS tx_sum,
    max(cpu_max)::bigint AS cpu_max,
    max(memory_max)::bigint AS memory_max,
    max(disk_max)::bigint AS disk_max,
    max(disk_read_max)::bigint AS disk_read_max,
    max(disk_write_max)::bigint AS disk_write_max,
    max(disk_read_ops_max)::bigint AS disk_read_ops_max,
    max(disk_write_ops_max)::bigint AS disk_write_ops_max,
    max(rx_max)::bigint AS rx_max,
    max(tx_max)::bigint AS tx_max
FROM metric_hourly
GROUP BY 1, 2, 3
WITH NO DATA;

ALTER MATERIALIZED VIEW metric_hourly SET (timescaledb.materialized_only = FALSE);
ALTER MATERIALIZED VIEW metric_daily SET (timescaledb.materialized_only = FALSE);

SELECT add_continuous_aggregate_policy('metric_hourly',
    start_offset => INTERVAL '23 hours', end_offset => INTERVAL '5 minutes',
    schedule_interval => INTERVAL '5 minutes');
SELECT add_continuous_aggregate_policy('metric_daily',
    start_offset => INTERVAL '3 days', end_offset => INTERVAL '1 hour',
    schedule_interval => INTERVAL '30 minutes');
SELECT add_retention_policy('metric_hourly', INTERVAL '90 days');
SELECT add_retention_policy('metric_daily', INTERVAL '730 days');
