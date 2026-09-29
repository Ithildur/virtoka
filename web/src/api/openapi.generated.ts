// Code generated from docs/openapi.json; DO NOT EDIT.
export interface paths {
    "/api/v1/auth/login": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_auth_login"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/logout": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_auth_logout"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/mfa/enrollment": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_auth_mfa_enrollment"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/mfa/enrollment/confirm": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_auth_mfa_enrollment_confirm"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/notifications": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_auth_notifications"];
        put: operations["put_api_v1_auth_notifications"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/password": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_auth_password"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/profile": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_auth_profile"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_auth_profile"];
        trace?: never;
    };
    "/api/v1/auth/session": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_auth_session"];
        put?: never;
        post: operations["post_api_v1_auth_session"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/session/impersonate": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Open the customer portal as an administrator */
        post: operations["post_api_v1_auth_session_impersonate"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/session/verify": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_auth_session_verify"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/ssh-keys": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_auth_ssh_keys"];
        put?: never;
        post: operations["post_api_v1_auth_ssh_keys"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/ssh-keys/{keyID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_auth_ssh_keys_keyID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/tokens": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_auth_tokens"];
        put?: never;
        post: operations["post_api_v1_auth_tokens"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/auth/tokens/{tokenID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_auth_tokens_tokenID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/availability-zones": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_availability_zones"];
        put?: never;
        post: operations["post_api_v1_availability_zones"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/availability-zones/{zoneID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_availability_zones_zoneID"];
        trace?: never;
    };
    "/api/v1/backend-inventory/{inventoryID}/import": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_backend_inventory_inventoryID_import"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/backend-inventory/{inventoryID}/import-preview": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_backend_inventory_inventoryID_import_preview"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/backup-plan-revisions/{revisionID}/retire": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_backup_plan_revisions_revisionID_retire"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/backup-plans": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_backup_plans"];
        put?: never;
        post: operations["post_api_v1_backup_plans"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/backup-plans/{planID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_backup_plans_planID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/backup-plans/{planID}/draft": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_backup_plans_planID_draft"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_backup_plans_planID_draft"];
        trace?: never;
    };
    "/api/v1/backup-plans/{planID}/publish": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_backup_plans_planID_publish"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/backup-plans/{planID}/revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_backup_plans_planID_revisions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/backup-repositories": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_backup_repositories"];
        put?: never;
        post: operations["post_api_v1_backup_repositories"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/backup-repositories/{repositoryID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_backup_repositories_repositoryID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/backup-repositories/{repositoryID}/revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_backup_repositories_repositoryID_revisions"];
        put?: never;
        post: operations["post_api_v1_backup_repositories_repositoryID_revisions"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/backups/retained": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_backups_retained"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/catalog-image-batches/delete": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_catalog_image_batches_delete"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/catalog-images": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_catalog_images"];
        put?: never;
        post: operations["post_api_v1_catalog_images"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/catalog-images/{imageID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_catalog_images_imageID"];
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_catalog_images_imageID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/catalog-images/{imageID}/enabled": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_catalog_images_imageID_enabled"];
        trace?: never;
    };
    "/api/v1/catalog-images/{imageID}/imports": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_catalog_images_imageID_imports"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/catalog-images/{imageID}/revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_catalog_images_imageID_revisions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/catalog-images/{imageID}/revisions/{revisionID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_catalog_images_imageID_revisions_revisionID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/console/{consoleID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_console_consoleID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/dashboard": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_dashboard"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/firewall-policies": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_firewall_policies"];
        put?: never;
        post: operations["post_api_v1_firewall_policies"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/firewall-policies/{policyID}/revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_firewall_policies_policyID_revisions"];
        put?: never;
        post: operations["post_api_v1_firewall_policies_policyID_revisions"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/firewall-policies/{policyID}/revisions/{revisionID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_firewall_policies_policyID_revisions_revisionID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/firewall-policies/{policyID}/revisions/{revisionID}/rollout-impact": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_firewall_policies_policyID_revisions_revisionID_rollout_impact"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/firewall-policies/{policyID}/revisions/{revisionID}/rollouts": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_firewall_policies_policyID_revisions_revisionID_rollouts"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/firewall-policy-assignments/{scope}/{scopeID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_firewall_policy_assignments_scope_scopeID"];
        put: operations["put_api_v1_firewall_policy_assignments_scope_scopeID"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/firewall-policy-assignments/{scope}/{scopeID}/rules": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Read Native NIC firewall rules */
        get: operations["get_api_v1_firewall_policy_assignments_scope_scopeID_rules"];
        /** Apply Native NIC firewall rules */
        put: operations["put_api_v1_firewall_policy_assignments_scope_scopeID_rules"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/group-invitations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_group_invitations"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/group-invitations/{invitationID}/response": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_group_invitations_invitationID_response"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/groups": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_groups"];
        put?: never;
        post: operations["post_api_v1_groups"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/groups/{groupID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_groups_groupID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_groups_groupID"];
        trace?: never;
    };
    "/api/v1/groups/{groupID}/close": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_groups_groupID_close"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/groups/{groupID}/delegations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_groups_groupID_delegations"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/groups/{groupID}/invitations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_groups_groupID_invitations"];
        put?: never;
        post: operations["post_api_v1_groups_groupID_invitations"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/groups/{groupID}/invitations/{invitationID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_groups_groupID_invitations_invitationID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/groups/{groupID}/memberships": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_groups_groupID_memberships"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/groups/{groupID}/memberships/{userID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_groups_groupID_memberships_userID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/groups/{groupID}/memberships/{userID}/role": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_groups_groupID_memberships_userID_role"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/groups/{groupID}/owner-restore": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_groups_groupID_owner_restore"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/groups/{groupID}/servers/{serverID}/delegations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put: operations["put_api_v1_groups_groupID_servers_serverID_delegations"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/host-batches/{action}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_host_batches_action"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts"];
        put?: never;
        post: operations["post_api_v1_hosts"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_hosts_hostID"];
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/availability-zone": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_hosts_hostID_availability_zone"];
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/capacity-policy": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_hosts_hostID_capacity_policy"];
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/control-identity-repairs": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_control_identity_repairs"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/default-revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_default_revisions"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/default-revisions/current": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_default_revisions_current"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/enabled": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_hosts_hostID_enabled"];
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/enrollment": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_hosts_hostID_enrollment"];
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/enrollment/host-key/confirm": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_enrollment_host_key_confirm"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/enrollment/host-key/probe": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_enrollment_host_key_probe"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/enrollment/install": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_enrollment_install"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/health": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_health"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/identity-rotations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_identity_rotations"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/inventory": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_inventory"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/ksm-policy": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_hosts_hostID_ksm_policy"];
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/maintenance": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_hosts_hostID_maintenance"];
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/management-endpoint": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_hosts_hostID_management_endpoint"];
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/manual-package": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_manual_package"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/meter": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_meter"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/meter/history": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_meter_history"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/meter/integrity-events/{eventID}/resolve": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_meter_integrity_events_eventID_resolve"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/metrics": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_metrics"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/network-configuration": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_network_configuration"];
        put: operations["put_api_v1_hosts_hostID_network_configuration"];
        post?: never;
        delete: operations["delete_api_v1_hosts_hostID_network_configuration"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/network-configuration/apply": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_network_configuration_apply"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/network-interfaces": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_network_interfaces"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/network-mappings": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_network_mappings"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/pairing": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_pairing"];
        put?: never;
        post: operations["post_api_v1_hosts_hostID_pairing"];
        delete: operations["delete_api_v1_hosts_hostID_pairing"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/refresh": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_refresh"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/removal-blockers": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_removal_blockers"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/remove": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_remove"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/resource-options": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_resource_options"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/settings": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_hosts_hostID_settings"];
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/storage-location-probes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_hosts_hostID_storage_location_probes"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/traffic-policy": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_hosts_hostID_traffic_policy"];
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/virtualization": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_hostID_virtualization"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/hosts/{hostID}/virtualization-defaults": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_hosts_hostID_virtualization_defaults"];
        trace?: never;
    };
    "/api/v1/hosts/settings": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_hosts_settings"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/image-copy-batches/delete": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_image_copy_batches_delete"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/image-revisions/{revisionID}/copies": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_image_revisions_revisionID_copies"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/image-revisions/{revisionID}/copy-targets": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_image_revisions_revisionID_copy_targets"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/image-subscriptions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_image_subscriptions"];
        put?: never;
        post: operations["post_api_v1_image_subscriptions"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/image-subscriptions/{subscriptionID}/enabled": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_image_subscriptions_subscriptionID_enabled"];
        trace?: never;
    };
    "/api/v1/image-subscriptions/{subscriptionID}/sync": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_image_subscriptions_subscriptionID_sync"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/ip-groups": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_ip_groups"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/ip-groups/{ipGroupID}/assignment-mode": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_ip_groups_ipGroupID_assignment_mode"];
        trace?: never;
    };
    "/api/v1/ip-groups/{ipGroupID}/availability-zone": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_ip_groups_ipGroupID_availability_zone"];
        trace?: never;
    };
    "/api/v1/network-policies/baseline": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_network_policies_baseline"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_networks"];
        put?: never;
        post: operations["post_api_v1_networks"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/{networkID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_networks_networkID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/{networkID}/delegation-prefixes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_networks_networkID_delegation_prefixes"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/{networkID}/host-bindings/{hostID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put: operations["put_api_v1_networks_networkID_host_bindings_hostID"];
        post?: never;
        delete: operations["delete_api_v1_networks_networkID_host_bindings_hostID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/{networkID}/prefixes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_networks_networkID_prefixes"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/{networkID}/prefixes/{prefixID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_networks_networkID_prefixes_prefixID"];
        put: operations["put_api_v1_networks_networkID_prefixes_prefixID"];
        post?: never;
        delete: operations["delete_api_v1_networks_networkID_prefixes_prefixID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/{networkID}/prefixes/{prefixID}/ranges": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_networks_networkID_prefixes_prefixID_ranges"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/{networkID}/prefixes/{prefixID}/reservations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_networks_networkID_prefixes_prefixID_reservations"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/{networkID}/prefixes/{prefixID}/reservations/{reservationID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_networks_networkID_prefixes_prefixID_reservations_reservationID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/emergency-blocks": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_networks_emergency_blocks"];
        put?: never;
        post: operations["post_api_v1_networks_emergency_blocks"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/emergency-blocks/{blockID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_networks_emergency_blocks_blockID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/emergency-blocks/{blockID}/approval": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_networks_emergency_blocks_blockID_approval"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/networks/emergency-blocks/{blockID}/revocation": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_networks_emergency_blocks_blockID_revocation"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/node-pairing/completion": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put: operations["put_api_v1_node_pairing_completion"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/node-pairing/identity": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put: operations["put_api_v1_node_pairing_identity"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notices": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_notices"];
        put?: never;
        post: operations["post_api_v1_notices"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notices/{noticeID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_notices_noticeID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notices/{noticeID}/{action}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_notices_noticeID_action"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notices/{noticeID}/audience": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_notices_noticeID_audience"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notices/{noticeID}/deliveries": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_notices_noticeID_deliveries"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notices/{noticeID}/revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_notices_noticeID_revisions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notices/inbox": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_notices_inbox"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notices/preview": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_notices_preview"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notifications/email": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_notifications_email"];
        put: operations["put_api_v1_notifications_email"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notifications/email/templates": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_notifications_email_templates"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notifications/email/templates/{eventKind}/{locale}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put: operations["put_api_v1_notifications_email_templates_eventKind_locale"];
        post?: never;
        delete: operations["delete_api_v1_notifications_email_templates_eventKind_locale"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notifications/webhooks": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_notifications_webhooks"];
        put?: never;
        post: operations["post_api_v1_notifications_webhooks"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/notifications/webhooks/{webhookID}/state": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_notifications_webhooks_webhookID_state"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/object-endpoints": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_object_endpoints"];
        put?: never;
        post: operations["post_api_v1_object_endpoints"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/object-endpoints/{endpointID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_object_endpoints_endpointID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/object-endpoints/{endpointID}/revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_object_endpoints_endpointID_revisions"];
        put?: never;
        post: operations["post_api_v1_object_endpoints_endpointID_revisions"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_operations"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations/{operationID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_operations_operationID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations/{operationID}/cancel": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_operations_operationID_cancel"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations/{operationID}/execution": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_operations_operationID_execution"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations/{operationID}/resolve-deletion": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_operations_operationID_resolve_deletion"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations/{operationID}/resolve-migration": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_operations_operationID_resolve_migration"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations/{operationID}/resolve-not-executed": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_operations_operationID_resolve_not_executed"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations/{operationID}/retain-volume": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_operations_operationID_retain_volume"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations/{operationID}/retry": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_operations_operationID_retry"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations/{operationID}/review": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_operations_operationID_review"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations/{operationID}/secret-claims": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_operations_operationID_secret_claims"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/operations/{operationID}/steps": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_operations_operationID_steps"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/options/backup-plan-revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_options_backup_plan_revisions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/options/install-images": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_options_install_images"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/options/install-resources": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_options_install_resources"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/options/plan-revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_options_plan_revisions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/options/profile-resources": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_options_profile_resources"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/options/profile-revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_options_profile_revisions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/options/profile-storages": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_options_profile_storages"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/options/servers": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_options_servers"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/options/users": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_options_users"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/options/users/{userID}/ssh-keys": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_options_users_userID_ssh_keys"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/plan-revisions/{revisionID}/retire": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_plan_revisions_revisionID_retire"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/plans": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_plans"];
        put?: never;
        post: operations["post_api_v1_plans"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/plans/{planID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_plans_planID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/plans/{planID}/draft": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_plans_planID_draft"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_plans_planID_draft"];
        trace?: never;
    };
    "/api/v1/plans/{planID}/publish": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_plans_planID_publish"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/plans/{planID}/revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_plans_planID_revisions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/provisioning-profile-revisions/{revisionID}/retire": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_provisioning_profile_revisions_revisionID_retire"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/provisioning-profiles": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_provisioning_profiles"];
        put?: never;
        post: operations["post_api_v1_provisioning_profiles"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/provisioning-profiles/{profileID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_provisioning_profiles_profileID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/provisioning-profiles/{profileID}/draft": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_provisioning_profiles_profileID_draft"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_provisioning_profiles_profileID_draft"];
        trace?: never;
    };
    "/api/v1/provisioning-profiles/{profileID}/publish": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_provisioning_profiles_profileID_publish"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/provisioning-profiles/{profileID}/revisions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_provisioning_profiles_profileID_revisions"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/queue/events": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_queue_events"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/remote-console/{assignmentID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_remote_console_assignmentID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/reverse-dns-providers": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_reverse_dns_providers"];
        put?: never;
        post: operations["post_api_v1_reverse_dns_providers"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/reverse-dns/requests": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_reverse_dns_requests"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/reverse-dns/requests/{requestID}/retry": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_reverse_dns_requests_requestID_retry"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/reverse-dns/requests/{requestID}/reviews": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_reverse_dns_requests_requestID_reviews"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/server-batches/{action}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_server_batches_action"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/server-batches/reinstall-images": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_server_batches_reinstall_images"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/server-delegations/{delegationID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_server_delegations_delegationID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/server-notices": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_server_notices"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers"];
        put?: never;
        post: operations["post_api_v1_servers"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/actions/{action}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_actions_action"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/actions/install": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_actions_install"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/addresses": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_addresses"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/administrative-state": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_servers_serverID_administrative_state"];
        trace?: never;
    };
    "/api/v1/servers/{serverID}/assignment-changes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_assignment_changes"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/audit": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_audit"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/backup-plan": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_backup_plan"];
        put: operations["put_api_v1_servers_serverID_backup_plan"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/backup-repositories": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_backup_repositories"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/backup-schedule": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_backup_schedule"];
        put: operations["put_api_v1_servers_serverID_backup_schedule"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/backups": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_backups"];
        put?: never;
        post: operations["post_api_v1_servers_serverID_backups"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/backups/{backupID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_servers_serverID_backups_backupID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/backups/{backupID}/restore": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_backups_backupID_restore"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/backups/{backupID}/restore-plan": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_backups_backupID_restore_plan"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/configuration": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_configuration"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/configuration-changes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_configuration_changes"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/configuration-plans": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_configuration_plans"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/console-tickets": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_console_tickets"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/credential-reveals": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_credential_reveals"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/destructive-lock": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put: operations["put_api_v1_servers_serverID_destructive_lock"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/hardware-changes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_hardware_changes"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/hardware-changes/{changeID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_servers_serverID_hardware_changes_changeID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/install-images": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_install_images"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/media": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_media"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/media-mounts": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_media_mounts"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/media-options": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_media_options"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/media/{assignmentID}/eject": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_media_assignmentID_eject"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/metrics": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_metrics"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/migration-completions": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_migration_completions"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/native-config-rollout-plan": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_native_config_rollout_plan"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/native-config-rollouts": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_native_config_rollouts"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/native-config-state": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_native_config_state"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/native-config-tracking": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_servers_serverID_native_config_tracking"];
        trace?: never;
    };
    "/api/v1/servers/{serverID}/network-interfaces": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_network_interfaces"];
        put?: never;
        post: operations["post_api_v1_servers_serverID_network_interfaces"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/network-interfaces/{nicID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_servers_serverID_network_interfaces_nicID"];
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_servers_serverID_network_interfaces_nicID"];
        trace?: never;
    };
    "/api/v1/servers/{serverID}/network-interfaces/{nicID}/address-reassignments": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_network_interfaces_nicID_address_reassignments"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/network-interfaces/{nicID}/addresses": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_network_interfaces_nicID_addresses"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/network-interfaces/{nicID}/addresses/{assignmentID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_servers_serverID_network_interfaces_nicID_addresses_assignmentID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/network-interfaces/{nicID}/firewall-status": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Read Native NIC firewall status and counters */
        get: operations["get_api_v1_servers_serverID_network_interfaces_nicID_firewall_status"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/network-interfaces/{nicID}/ipv4-blocks/{allocationID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_servers_serverID_network_interfaces_nicID_ipv4_blocks_allocationID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/network-interfaces/{nicID}/tenant-firewall": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        /** Read a Native NIC's tenant firewall */
        get: operations["get_api_v1_servers_serverID_network_interfaces_nicID_tenant_firewall"];
        /** Apply a Native NIC's tenant firewall */
        put: operations["put_api_v1_servers_serverID_network_interfaces_nicID_tenant_firewall"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/network-options": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_network_options"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/normalization-plans": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_normalization_plans"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/normalization-plans/{planID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_normalization_plans_planID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/normalization-plans/{planID}/execution": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_normalization_plans_planID_execution"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/password-resets": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_password_resets"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/plan-change-options": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_plan_change_options"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/plan-changes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_plan_changes"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/preallocation": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_servers_serverID_preallocation"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/pve-lock": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_pve_lock"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/rebinds": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_rebinds"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/reinstall-images": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_reinstall_images"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/remote-console": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_remote_console"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/rescue-images": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_rescue_images"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/reverse-dns": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_reverse_dns"];
        put?: never;
        post: operations["post_api_v1_servers_serverID_reverse_dns"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/serial-console-tickets": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        /** Open a QEMU browser serial console */
        post: operations["post_api_v1_servers_serverID_serial_console_tickets"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/ssh-key-options": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_ssh_key_options"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/storage-options": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_storage_options"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/unlock": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_unlock"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/volumes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_servers_serverID_volumes"];
        put?: never;
        post: operations["post_api_v1_servers_serverID_volumes"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/volumes/{volumeID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_servers_serverID_volumes_volumeID"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/volumes/{volumeID}/attachment": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete: operations["delete_api_v1_servers_serverID_volumes_volumeID_attachment"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/volumes/{volumeID}/attachments": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_volumes_volumeID_attachments"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/{serverID}/volumes/{volumeID}/growths": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_serverID_volumes_volumeID_growths"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/servers/preallocations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_servers_preallocations"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/storage-locations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_storage_locations"];
        put?: never;
        post: operations["post_api_v1_storage_locations"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/storage-pools": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_storage_pools"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/system/appearance": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_system_appearance"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/system/appearance/{asset}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_system_appearance_asset"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/system/audit": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_system_audit"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/system/credential-key/rotations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_system_credential_key_rotations"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/system/release-trust/rotations": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_system_release_trust_rotations"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/system/settings": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_system_settings"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/system/settings/{key}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_system_settings_key"];
        trace?: never;
    };
    "/api/v1/system/status": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_system_status"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/system/update": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_system_update"];
        put?: never;
        post: operations["post_api_v1_system_update"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/system/update/nodes/{hostID}/retry": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_system_update_nodes_hostID_retry"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/system/update/recover": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_system_update_recover"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/system/virtualization-settings": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_system_virtualization_settings"];
        trace?: never;
    };
    "/api/v1/usage/cycles": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_usage_cycles"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/usage/cycles/{cycleID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_usage_cycles_cycleID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/usage/cycles/{cycleID}/evidence": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_usage_cycles_cycleID_evidence"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/usage/cycles/{cycleID}/evidence/export": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_usage_cycles_cycleID_evidence_export"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/usage/cycles/{cycleID}/export": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_usage_cycles_cycleID_export"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/usage/hosts": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_usage_hosts"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/users": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_users"];
        put?: never;
        post: operations["post_api_v1_users"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/users/{userID}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_users_userID"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch: operations["patch_api_v1_users_userID"];
        trace?: never;
    };
    "/api/v1/users/{userID}/groups": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_users_userID_groups"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/users/{userID}/lifecycle": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_users_userID_lifecycle"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/users/{userID}/mfa": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_users_userID_mfa"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/users/{userID}/mfa/recovery-codes": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_users_userID_mfa_recovery_codes"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/users/{userID}/notifications": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_v1_users_userID_notifications"];
        put: operations["put_api_v1_users_userID_notifications"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/users/{userID}/password-reset": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_users_userID_password_reset"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/users/{userID}/role": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_users_userID_role"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/v1/users/batch/lifecycle": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_v1_users_batch_lifecycle"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/vf/v1/servers": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_vf_v1_servers"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/vf/v1/servers/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_vf_v1_servers_id"];
        put?: never;
        post?: never;
        delete: operations["delete_api_vf_v1_servers_id"];
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/vf/v1/servers/{id}/package/{package}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put: operations["put_api_vf_v1_servers_id_package_package"];
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/vf/v1/servers/{id}/suspend": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_vf_v1_servers_id_suspend"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/vf/v1/servers/{id}/unsuspend": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_vf_v1_servers_id_unsuspend"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/vf/v1/token_authenticate/": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_vf_v1_token_authenticate_"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/vf/v1/users": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_vf_v1_users"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/vf/v1/users/{ref}/byExtRelation": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_api_vf_v1_users_ref_byExtRelation"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/vf/v1/users/{ref}/byExtRelation/resetPassword": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_vf_v1_users_ref_byExtRelation_resetPassword"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/api/vf/v1/users/{ref}/serverAuthenticationTokens/{id}": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get?: never;
        put?: never;
        post: operations["post_api_vf_v1_users_ref_serverAuthenticationTokens_id"];
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/health/live": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_health_live"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
    "/health/ready": {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        get: operations["get_health_ready"];
        put?: never;
        post?: never;
        delete?: never;
        options?: never;
        head?: never;
        patch?: never;
        trace?: never;
    };
}
export type webhooks = Record<string, never>;
export interface components {
    schemas: {
        "auth.accountProfileChangeRequest": {
            email: string;
            first_name: string;
            last_name: string;
        };
        "auth.accountProfileView": {
            principal: components["schemas"]["domain.AuthPrincipal"];
            token_scopes: string[];
            user?: components["schemas"]["domain.User"];
        };
        "auth.apiTokenRequest": {
            /** Format: date-time */
            expires_at?: string;
            name: string;
            scopes: string[];
        };
        "auth.APITokenResult": {
            bearer?: string;
            reused: boolean;
            token: components["schemas"]["domain.APIToken"];
        };
        "auth.changeAccountProfileView": {
            user: components["schemas"]["domain.User"];
        };
        "auth.createOwnSSHKeyView": {
            key: components["schemas"]["domain.UserSSHKey"];
        };
        "auth.listOwnSSHKeysView": {
            items: components["schemas"]["domain.UserSSHKey"][];
        };
        "auth.loginRequest": {
            account: string;
            password: string;
            second_factor?: string;
            without_mfa_confirmed?: boolean;
        };
        "auth.loginView": {
            principal: components["schemas"]["domain.AuthPrincipal"];
        };
        "auth.mfaEnrollmentConfirmRequest": {
            challenge_token: string;
            code: string;
            generate_recovery_codes?: boolean;
        };
        "auth.MFAEnrollmentConfirmResult": {
            recovery_codes: string[];
        };
        "auth.mfaEnrollmentStartRequest": {
            account: string;
            password: string;
        };
        "auth.MFAEnrollmentStartResult": {
            challenge_token: string;
            /** Format: date-time */
            expires_at: string;
            qr_code: string;
            secret: string;
            uri: string;
        };
        "auth.passwordChangeRequest": {
            current_password: string;
            new_password: string;
        };
        "auth.renewSessionView": {
            principal: components["schemas"]["domain.AuthPrincipal"];
        };
        "auth.sessionVerifyRequest": {
            password: string;
            second_factor?: string;
        };
        "auth.sessionView": {
            principal: components["schemas"]["domain.AuthPrincipal"];
        };
        "auth.userSSHKeyInput": {
            name: string;
            public_key: string;
        };
        "availability_zones.createAvailabilityZoneView": {
            availability_zone: components["schemas"]["domain.AvailabilityZone"];
            reused: boolean;
        };
        "backup_plans.createBackupPlanView": {
            draft: components["schemas"]["domain.BackupPlanDraft"];
            plan: components["schemas"]["domain.BackupPlan"];
            reused: boolean;
        };
        "backup_repositories.createBackupRepositoryView": {
            backup_repository: components["schemas"]["domain.BackupRepositoryView"];
            reused: boolean;
        };
        "backups.backupCreateInput": {
            repository_id: string;
        };
        "backups.backupRestoreInput": {
            destination_storage_pool_id?: string;
            expected_revision: string;
            overwrite_policy: components["schemas"]["domain.BackupRestorePolicy"];
            start_after_restore: boolean;
        };
        "backups.deleteServerBackupInput": Record<string, never>;
        "catalog_image_batches.catalogImageBatchDeleteRequest": {
            image_ids: string[];
        };
        "catalog_image_batches.catalogImageBatchDeleteResult": {
            error_code?: string;
            image?: components["schemas"]["domain.CatalogImage"];
            image_id: string;
        };
        "catalog_image_batches.deleteCatalogImageBatchView": {
            items: components["schemas"]["catalog_image_batches.catalogImageBatchDeleteResult"][];
        };
        "catalog_images.createCatalogImageView": {
            image: components["schemas"]["domain.CatalogImage"];
            reused: boolean;
            revision: components["schemas"]["domain.ImageRevision"];
        };
        "control.AvailabilityZoneChange": {
            availability_zone_id: string;
        };
        "control.AvailabilityZoneCreate": {
            name: string;
        };
        "control.AvailabilityZoneRename": {
            name: string;
        };
        "control.BackupPlanCreate": {
            name: string;
        };
        "control.BackupPlanDraftUpdate": {
            expected_revision: number;
            policy: components["schemas"]["domain.BackupPolicy"];
        };
        "control.BackupRepositoryCreate": {
            name: string;
            pbs_token_id?: string;
            pbs_token_secret?: string;
            spec: components["schemas"]["domain.BackupRepositorySpec"];
        };
        "control.BackupRepositoryRevisionCreate": {
            pbs_token_id?: string;
            pbs_token_secret?: string;
            spec: components["schemas"]["domain.BackupRepositorySpec"];
        };
        "control.BackupRestorePlan": {
            backup_id: string;
            binding_generation: number;
            /** Format: date-time */
            captured_at: string;
            current_revision: string;
            destination_storages: components["schemas"]["domain.BackupRestoreStorage"][];
            overwrite_policy: components["schemas"]["domain.BackupRestorePolicy"];
            server_id: string;
        };
        "control.CatalogImageCreate": {
            kind: components["schemas"]["domain.CatalogImageKind"];
            name: string;
            revision: components["schemas"]["control.ImageImportCreate"];
        };
        "control.EmergencyNetworkBlockCreate": {
            confirmation: string;
            deny: components["schemas"]["domain.NICDenyRule"][];
            /** Format: date-time */
            expires_at: string;
            reason: string;
            scope: components["schemas"]["domain.EmergencyNetworkScope"];
            scope_id?: string;
        };
        "control.EmergencyNetworkBlockDecision": {
            confirmation: string;
            reason?: string;
        };
        "control.FirewallPolicyAssign": {
            revision_id?: string;
        };
        "control.FirewallPolicyCreate": {
            name: string;
            rules: components["schemas"]["domain.NICFirewallRule"][];
        };
        "control.FirewallPolicyCreated": {
            policy: components["schemas"]["domain.FirewallPolicy"];
            revision: components["schemas"]["domain.FirewallPolicyRevision"];
        };
        "control.FirewallPolicyRevisionPublish": {
            rules: components["schemas"]["domain.NICFirewallRule"][];
        };
        "control.FirewallPolicyRollout": {
            impact_digest?: string;
            targets?: components["schemas"]["domain.FirewallPolicyRolloutTarget"][];
        };
        "control.GroupClose": {
            reason: string;
        };
        "control.GroupCreate": {
            name: string;
        };
        "control.GroupInvitationCreate": {
            /** Format: date-time */
            expires_at: string;
            invitee_email: string;
        };
        "control.GroupInvitationRespond": {
            accept: boolean;
        };
        "control.GroupInvitationRevoke": {
            reason: string;
        };
        "control.GroupMembershipRemove": {
            expected_generation: number;
            reason: string;
        };
        "control.GroupMembershipRoleChange": {
            expected_generation: number;
            role: components["schemas"]["domain.GroupRole"];
        };
        "control.GroupOwnerRestore": {
            user_id: string;
        };
        "control.GroupRename": {
            name: string;
        };
        "control.HostCreate": {
            availability_zone_id: string;
            data_plane_address?: string;
            name: string;
            provider_profile: components["schemas"]["domain.ProviderProfile"];
            ssh_address: string;
            ssh_port: number;
        };
        "control.HostDefaultPublish": {
            defaults: components["schemas"]["domain.HostSafeDefaults"];
            expected_revision: number;
        };
        "control.HostRename": {
            name: string;
        };
        "control.ImageImportCreate": {
            contract: components["schemas"]["domain.ImageContract"];
            sha256?: string;
            source_url: string;
        };
        "control.IPGroupAddressAssignmentModeChange": {
            address_assignment_mode: components["schemas"]["domain.AddressAssignmentMode"];
        };
        "control.IPGroupAvailabilityZoneChange": {
            availability_zone_id: string;
        };
        "control.MailPreferenceChange": {
            disabled_event_kinds: string[];
            locale: string;
        };
        "control.MailSettingsChange": {
            driver: components["schemas"]["domain.MailDriver"];
            event_kinds: string[];
            from_email: string;
            from_name: string;
            host: string;
            password?: string;
            port: number;
            tls_mode: components["schemas"]["domain.MailTLSMode"];
            username: string;
        };
        "control.MailTemplateChange": {
            body: string;
            subject: string;
        };
        "control.MaintenanceChange": {
            expected_revision: number;
            spec?: components["schemas"]["domain.MaintenanceSpec"];
        };
        "control.MeterAuditResolution": {
            reason: string;
        };
        "control.NativeConfigRolloutPlan": {
            host_default_revision_id: string;
            pending_revision_id: string;
            plan: components["schemas"]["domain.ServerConfigurationPlan"];
        };
        "control.NativeConfigTrackingChange": {
            expected_revision: string;
            policy: components["schemas"]["domain.NativeConfigTrackingPolicy"];
        };
        "control.NetworkConfigurationRevision": {
            expected_revision: number;
        };
        "control.NetworkCreate": {
            bindings: components["schemas"]["control.NetworkHostBindingCreate"][];
            capabilities: components["schemas"]["domain.NetworkCapabilities"];
            counts_toward_allowance: boolean;
            delegations: components["schemas"]["control.NetworkDelegationCreate"][];
            dns: string[];
            kind: components["schemas"]["domain.NetworkKind"];
            name: string;
            prefixes: components["schemas"]["control.NetworkPrefixCreate"][];
            provider_id: string;
            reverse_dns_provider_id?: string;
            topology: components["schemas"]["domain.NetworkTopology"];
            vlan_id?: number;
        };
        "control.NetworkCreated": {
            bindings: components["schemas"]["domain.NetworkHostBinding"][];
            network: components["schemas"]["domain.Network"];
            operations?: components["schemas"]["domain.Operation"][];
            prefixes: components["schemas"]["domain.NetworkPrefix"][];
        };
        "control.NetworkDelegationCreate": {
            availability_zone_id: string;
            delegated_prefix_length: number;
            prefix: string;
        };
        "control.NetworkHostBindingCreate": {
            host_id: number;
            target: components["schemas"]["domain.NetworkHostTarget"];
        };
        "control.NetworkIPRangeCreate": {
            all?: boolean;
            end: string;
            start: string;
        };
        "control.NetworkIPReservationCreate": {
            end: string;
            reason: string;
            start: string;
        };
        "control.NetworkPrefixCreate": {
            address_assignment_mode: components["schemas"]["domain.AddressAssignmentMode"];
            allocation_end: string;
            allocation_start: string;
            availability_zone_id: string;
            gateway: string;
            prefix: string;
        };
        "control.NetworkPrefixDeleted": {
            operations?: components["schemas"]["domain.Operation"][];
            prefix: components["schemas"]["domain.NetworkPrefix"];
        };
        "control.NICFirewallApply": {
            expected_sequence: number;
            rules: components["schemas"]["domain.NICFirewallRule"][];
        };
        "control.ObjectEndpointCreate": {
            credential: components["schemas"]["control.ObjectEndpointCredentialCreate"];
            name: string;
            spec: components["schemas"]["domain.ObjectEndpointSpec"];
        };
        "control.ObjectEndpointCredentialCreate": {
            access_key_id?: string;
            password?: string;
            private_key?: string;
            secret_access_key?: string;
            session_token?: string;
            username?: string;
        };
        "control.ObjectEndpointRevisionCreate": {
            credential: components["schemas"]["control.ObjectEndpointCredentialCreate"];
            spec: components["schemas"]["domain.ObjectEndpointSpec"];
        };
        "control.OwnerChange": {
            owner_id: string;
            reason: string;
        };
        "control.PlanChange": {
            plan_revision_id: string;
            reason: string;
        };
        "control.PlanCreate": {
            name: string;
        };
        "control.PlanDraftUpdate": {
            expected_revision: number;
            spec: components["schemas"]["domain.PlanSpec"];
        };
        "control.ProfileCreate": {
            name: string;
            spec: components["schemas"]["domain.ProvisioningProfileSpec"];
        };
        "control.ProfileDraftUpdate": {
            expected_revision: number;
            spec: components["schemas"]["domain.ProvisioningProfileSpec"];
        };
        "control.PublishDraft": {
            expected_revision: number;
        };
        "control.PVEGuestLock": {
            binding_generation: number;
            observation: components["schemas"]["nodeproto.LifecycleObservation"];
        };
        "control.RemoteConsoleAccess": {
            enabled: boolean;
            password?: string;
            url?: string;
        };
        "control.RetireRevision": {
            reason: string;
        };
        "control.ReverseDNSProviderCreate": {
            algorithm: string;
            approval_required: boolean;
            key_name: string;
            name: string;
            secret: string;
            server: string;
            timeout_seconds: number;
            ttl: number;
            zone: string;
        };
        "control.ReverseDNSRequestCreate": {
            assignment_id: string;
            hostname: string;
        };
        "control.ReverseDNSReview": {
            approve: boolean;
            reason: string;
        };
        "control.RevisionRetired": {
            id: string;
            /** Format: date-time */
            retired_at: string;
        };
        "control.ServerBackupPlanChange": {
            reason: string;
            revision_id: string;
        };
        "control.ServerBackupScheduleChange": {
            enabled: boolean;
            expected_revision: number;
            interval_hours: number;
            repository_id?: string;
            start_minute_utc: number;
        };
        "control.ServerDelegationChange": {
            actions: components["schemas"]["domain.Action"][];
            membership_id: string;
        };
        "control.ServerDelegationRevoke": {
            expected_generation: number;
            reason: string;
        };
        "control.ServerDestructiveLockChange": {
            enabled: boolean;
        };
        "control.ServerStateChange": {
            state: components["schemas"]["domain.AdministrativeState"];
        };
        "control.StorageLocationCreate": {
            confirmed_mount_identity: string;
            confirmed_root_path: string;
            host_id: number;
            name: string;
            root_path: string;
        };
        "control.TenantFirewallApply": {
            enabled?: boolean;
            expected_sequence: number;
            rules?: components["schemas"]["domain.NICFirewallRule"][];
        };
        "control.UserCreate": {
            email: string;
            first_name: string;
            last_name: string;
            password: string;
            role: components["schemas"]["domain.Role"];
        };
        "control.UserLifecycleBatchChange": {
            lifecycle: components["schemas"]["domain.UserLifecycle"];
            user_ids: string[];
        };
        "control.UserLifecycleChange": {
            lifecycle: components["schemas"]["domain.UserLifecycle"];
        };
        "control.UserPasswordReset": {
            password: string;
        };
        "control.UserProfileChange": {
            email: string;
            first_name: string;
            last_name: string;
        };
        "control.UserRoleChange": {
            role: components["schemas"]["domain.Role"];
        };
        "control.WebhookCreate": {
            event_kinds: string[];
            name: string;
            secret: string;
            url: string;
        };
        "control.WebhookState": {
            enabled: boolean;
        };
        /** @enum {string} */
        "domain.Action": "backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow";
        /** @enum {string} */
        "domain.AddressAssignmentMode": "individual" | "whole_24";
        /** @enum {string} */
        "domain.AdministrativeState": "enabled" | "held";
        /** @enum {string} */
        "domain.AllocationLifecycle": "active" | "released" | "reserved";
        "domain.APIToken": {
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            expires_at?: string;
            id: string;
            /** Format: date-time */
            last_used_at?: string;
            name: string;
            owner_principal_id: string;
            owner_principal_kind: components["schemas"]["domain.PrincipalKind"];
            owner_scope_id?: string;
            prefix: string;
            /** Format: date-time */
            revoked_at?: string;
            role: components["schemas"]["domain.Role"];
            scopes: string[];
        };
        "domain.AppliedHostStateSummary": {
            /** Format: date-time */
            committed_at: string;
            generation: number;
            nic_policy_count: number;
            nic_policy_digest: string;
            nic_policy_generation: number;
        };
        "domain.AuditEvent": {
            action: string;
            actor: components["schemas"]["domain.PrincipalRef"];
            actor_display_name: string;
            actor_email?: string;
            after: unknown;
            before: unknown;
            binding_generation?: number;
            /** Format: date-time */
            created_at: string;
            delegation_generation?: number;
            delegation_id?: string;
            group_id?: string;
            host_id?: number;
            id: string;
            impersonated_user_id?: string;
            impersonated_user_name?: string;
            membership_generation?: number;
            membership_id?: string;
            operation_id?: string;
            owner_id?: string;
            provider_id?: string;
            request_id: string;
            resource: components["schemas"]["domain.ResourceRef"];
            result: components["schemas"]["domain.AuditResult"];
            server_id?: string;
        };
        /** @enum {string} */
        "domain.AuditResult": "accepted" | "denied" | "failed" | "resolved" | "succeeded";
        "domain.AuthPrincipal": {
            /** Format: date-time */
            authenticated_at: string;
            display_name: string;
            id: string;
            impersonator_id?: string;
            kind: components["schemas"]["domain.PrincipalKind"];
            owner_scope_id?: string;
            role: components["schemas"]["domain.Role"];
            scopes?: string[];
            session_id?: string;
            token_id?: string;
        };
        "domain.AvailabilityZone": {
            /** Format: date-time */
            created_at: string;
            default: boolean;
            host_count: number;
            id: string;
            ipv4_group_count: number;
            ipv6_group_count: number;
            name: string;
            number: number;
            server_count: number;
            /** Format: date-time */
            updated_at: string;
        };
        /** @enum {string} */
        "domain.BackendClassification": "bound" | "conflict" | "drift" | "missing" | "unclaimed";
        /** @enum {string} */
        "domain.BackendDriftKind": "canonical_configuration" | "compatible_configuration" | "placement" | "storage_object" | "unknown_provider_configuration";
        "domain.BackendInventory": {
            classification: components["schemas"]["domain.BackendClassification"];
            configuration_digest?: string;
            display_name: string;
            drift_kinds?: components["schemas"]["domain.BackendDriftKind"][];
            host_id: number;
            id: string;
            kind: components["schemas"]["domain.ServerKind"];
            management_level?: components["schemas"]["domain.NativeManagementLevel"];
            native?: components["schemas"]["domain.NativeBindingRef"];
            /** Format: date-time */
            observed_at: string;
            provider_id: string;
            pve?: components["schemas"]["domain.PVEBindingRef"];
            server_id?: string;
        };
        "domain.BackupAccessPolicy": {
            create: boolean;
            delete: boolean;
            schedule: boolean;
            view: boolean;
        };
        /** @enum {string} */
        "domain.BackupConsistency": "crash_consistent" | "guest_frozen";
        /** @enum {string} */
        "domain.BackupConsistencyFailure": "allow_crash_consistent" | "fail";
        "domain.BackupExecutionPolicy": {
            bandwidth_limit_bps: components["schemas"]["domain.Bytes"];
            io_limit_bps: components["schemas"]["domain.Bytes"];
            max_concurrent_per_host: number;
        };
        /** @enum {string} */
        "domain.BackupHealth": "corrupt" | "healthy" | "missing" | "pending";
        "domain.BackupPlan": {
            /** Format: date-time */
            created_at: string;
            id: string;
            lifecycle: components["schemas"]["domain.PlanLifecycle"];
            name: string;
            /** Format: date-time */
            updated_at: string;
        };
        "domain.BackupPlanDraft": {
            plan_id: string;
            policy: components["schemas"]["domain.BackupPolicy"];
            revision: number;
            /** Format: date-time */
            updated_at: string;
            updated_by: string;
        };
        "domain.BackupPlanRevision": {
            id: string;
            number: number;
            plan_id: string;
            policy: components["schemas"]["domain.BackupPolicy"];
            /** Format: date-time */
            published_at: string;
            /** Format: date-time */
            retired_at?: string;
        };
        "domain.BackupPolicy": {
            access: components["schemas"]["domain.BackupAccessPolicy"];
            consistency?: components["schemas"]["domain.BackupConsistency"];
            consistency_failure?: components["schemas"]["domain.BackupConsistencyFailure"];
            execution: components["schemas"]["domain.BackupExecutionPolicy"];
            retention: components["schemas"]["domain.BackupRetentionPolicy"];
            schedule: components["schemas"]["domain.BackupSchedulePolicy"];
        };
        /** @enum {string} */
        "domain.BackupRepositoryCredentialKind": "data_key" | "none" | "pbs_token_data_key" | "pbs_token";
        "domain.BackupRepositoryObjectEndpoint": {
            lifecycle: components["schemas"]["domain.ResourceLifecycle"];
            name: string;
            revision_number: number;
        };
        "domain.BackupRepositoryRevision": {
            credential_kind: components["schemas"]["domain.BackupRepositoryCredentialKind"];
            credential_present: boolean;
            id: string;
            number: number;
            /** Format: date-time */
            published_at: string;
            published_by: string;
            repository_id: string;
            spec: components["schemas"]["domain.BackupRepositorySpec"];
        };
        "domain.BackupRepositorySpec": {
            /** @constant */
            driver: "provider_storage";
            encryption_required: boolean;
            provider_storage: {
                host_id: number;
                storage: {
                    storage_location_id?: string;
                    storage_pool_id?: string;
                };
            };
        } | {
            /** @constant */
            driver: "object";
            encryption_required: boolean;
            object: {
                endpoint_revision_id: string;
            };
        } | {
            /** @constant */
            driver: "pbs";
            encryption_required: boolean;
            pbs: {
                datastore: string;
                fingerprint: string;
                host: string;
                namespace?: string;
                port: number;
            };
        };
        "domain.BackupRepositoryView": {
            /** Format: date-time */
            created_at: string;
            id: string;
            latest_revision: components["schemas"]["domain.BackupRepositoryRevision"];
            lifecycle: components["schemas"]["domain.ResourceLifecycle"];
            name: string;
            object_endpoint?: components["schemas"]["domain.BackupRepositoryObjectEndpoint"];
            /** Format: date-time */
            updated_at: string;
        };
        /** @enum {string} */
        "domain.BackupRestorePolicy": "replace_all";
        "domain.BackupRestoreStorage": {
            id: string;
            name: string;
        };
        "domain.BackupRetentionPolicy": {
            keep_daily: number;
            keep_last: number;
            keep_monthly: number;
            keep_weekly: number;
            keep_yearly: number;
            max_age_hours: number;
            max_bytes: components["schemas"]["domain.Bytes"];
            max_objects: number;
        };
        "domain.BackupSchedulePolicy": {
            default_interval_hours: number;
            forced_full_interval_hours: number;
            health_check_interval_hours: number;
            maximum_interval_hours: number;
            minimum_interval_hours: number;
            window_duration_minutes: number;
            window_start_minute_utc: number;
        };
        /** @enum {string} */
        "domain.BackupState": "creating" | "deleting" | "failed" | "missing" | "ready";
        "domain.BlockIOPolicy": {
            read_bps?: components["schemas"]["domain.Bytes"];
            read_iops?: number;
            write_bps?: components["schemas"]["domain.Bytes"];
            write_iops?: number;
        };
        /** Format: uint64-decimal */
        "domain.Bytes": `${bigint}`;
        /** @enum {string} */
        "domain.Capability": "backup.create" | "backup.delete" | "backup.restore" | "data_transfer.serve" | "image.delete" | "image.import" | "inventory.read" | "media.read" | "media.write" | "meter.read" | "metrics.read" | "network.read" | "network.write" | "server.addresses.read" | "server.configure" | "server.console" | "server.destroy" | "server.unlock" | "server.import" | "server.migrate" | "server.password_reset" | "server.power_off" | "server.provision" | "server.reboot" | "server.reinstall" | "server.rescue" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "storage.write" | "usage.enforce";
        "domain.CapabilitySet": components["schemas"]["domain.Capability"][];
        "domain.CatalogImage": {
            /** Format: date-time */
            created_at: string;
            enabled: boolean;
            id: string;
            kind: components["schemas"]["domain.CatalogImageKind"];
            lifecycle: components["schemas"]["domain.ImageLifecycle"];
            name: string;
            name_conflict?: boolean;
            subscription_id?: string;
            subscription_name?: string;
            /** Format: date-time */
            updated_at: string;
        };
        /** @enum {string} */
        "domain.CatalogImageKind": "bootable" | "install_media";
        "domain.ConfigurationChange": {
            after: unknown;
            before: unknown;
            effect: components["schemas"]["domain.ConfigurationEffect"];
            field: string;
        };
        /** @enum {string} */
        "domain.ConfigurationEffect": "live" | "reboot_required" | "stop_required";
        "domain.ConfigurationReservation": {
            additional: components["schemas"]["domain.ResourceLimits"];
            after: components["schemas"]["domain.ResourceLimits"];
            before: components["schemas"]["domain.ResourceLimits"];
        };
        /** @enum {string} */
        "domain.CounterBoundary": "cycle" | "host_restart" | "interface" | "migration" | "node_update" | "" | "server_stop" | "source_start";
        "domain.DatabaseStatus": {
            active_connections: number;
            continuous_aggregates: number;
            engine: string;
            failed_jobs: number;
            hypertables: number;
            max_connections: number;
            overdue_jobs: number;
            policy_job_lag_seconds: number;
            policy_jobs: number;
            retention_lag_seconds: number;
            schema_version: number;
            size_bytes: components["schemas"]["domain.Bytes"];
            state: string;
            timescale_version: string;
            version: string;
        };
        "domain.EffectiveInterval": {
            /** Format: date-time */
            effective_from: string;
            /** Format: date-time */
            effective_until?: string;
        };
        "domain.EmergencyNetworkBlock": {
            approval_required: boolean;
            /** Format: date-time */
            approved_at?: string;
            approved_by?: components["schemas"]["domain.PrincipalRef"];
            /** Format: date-time */
            created_at: string;
            created_by: components["schemas"]["domain.PrincipalRef"];
            deny: components["schemas"]["domain.NICDenyRule"][];
            /** Format: date-time */
            expires_at: string;
            id: string;
            reason: string;
            /** Format: date-time */
            revoked_at?: string;
            revoked_by?: components["schemas"]["domain.PrincipalRef"];
            scope: components["schemas"]["domain.EmergencyNetworkScope"];
            scope_id?: string;
            state: components["schemas"]["domain.EmergencyNetworkBlockState"];
        };
        /** @enum {string} */
        "domain.EmergencyNetworkBlockState": "active" | "expired" | "pending" | "revoked";
        /** @enum {string} */
        "domain.EmergencyNetworkEnforcementState": "enforced" | "not_enforced" | "pending";
        "domain.EmergencyNetworkHostEnforcement": {
            host_id: number;
            operation_id: string;
            operation_state: components["schemas"]["domain.OperationState"];
            problem_code?: string;
            state: components["schemas"]["domain.EmergencyNetworkEnforcementState"];
        };
        /** @enum {string} */
        "domain.EmergencyNetworkScope": "global" | "host" | "nic" | "network" | "provider" | "server";
        "domain.FirewallPolicy": {
            /** Format: date-time */
            created_at: string;
            id: string;
            lifecycle: components["schemas"]["domain.ResourceLifecycle"];
            name: string;
            /** Format: date-time */
            updated_at: string;
        };
        "domain.FirewallPolicyAssignment": {
            /** Format: date-time */
            assigned_at: string;
            assigned_by: string;
            local_rules?: components["schemas"]["domain.NICFirewallRule"][];
            revision_id?: string;
            scope: components["schemas"]["domain.FirewallPolicyScope"];
            scope_id: string;
            sequence: number;
        };
        "domain.FirewallPolicyImpact": {
            digest: string;
            host_ids: number[];
            revision_id: string;
            targets: components["schemas"]["domain.FirewallPolicyRolloutTarget"][];
        };
        "domain.FirewallPolicyRevision": {
            id: string;
            number: number;
            policy_id: string;
            /** Format: date-time */
            published_at: string;
            published_by: string;
            rules: components["schemas"]["domain.NICFirewallRule"][];
        };
        "domain.FirewallPolicyRolloutTarget": {
            expected_revision_id: string;
            scope: components["schemas"]["domain.FirewallPolicyScope"];
            scope_id: string;
        };
        /** @enum {string} */
        "domain.FirewallPolicyScope": "host" | "nic" | "network" | "server";
        "domain.FirewallPolicyView": {
            /** Format: date-time */
            created_at: string;
            id: string;
            latest_revision?: components["schemas"]["domain.FirewallPolicyRevision"];
            lifecycle: components["schemas"]["domain.ResourceLifecycle"];
            name: string;
            /** Format: date-time */
            updated_at: string;
        };
        "domain.Group": {
            close_reason?: string;
            /** Format: date-time */
            closed_at?: string;
            /** Format: date-time */
            created_at: string;
            creator_user_id: string;
            id: string;
            lifecycle: components["schemas"]["domain.GroupLifecycle"];
            name: string;
            /** Format: date-time */
            updated_at: string;
        };
        "domain.GroupDelegation": {
            actions: components["schemas"]["domain.Action"][];
            end_reason?: string;
            generation: number;
            grantee_membership_id: string;
            grantee_name: string;
            grantor_name: string;
            grantor_user_id: string;
            group_id: string;
            id: string;
            interval: components["schemas"]["domain.EffectiveInterval"];
            membership_generation: number;
            owner_assignment_id: string;
            server_id: string;
            server_name: string;
        };
        "domain.GroupInvitation": {
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            expires_at: string;
            group_id: string;
            group_name: string;
            id: string;
            invitee_email: string;
            invitee_user_id?: string;
            inviter_user_id: string;
            /** Format: date-time */
            responded_at?: string;
            state: components["schemas"]["domain.GroupInvitationState"];
        };
        /** @enum {string} */
        "domain.GroupInvitationState": "accepted" | "expired" | "pending" | "rejected" | "revoked";
        /** @enum {string} */
        "domain.GroupLifecycle": "active" | "closed" | "closing" | "owner_unavailable";
        "domain.GroupMember": {
            last_name: string;
            membership: components["schemas"]["domain.GroupMembership"];
            user_lifecycle: components["schemas"]["domain.UserLifecycle"];
        };
        "domain.GroupMembership": {
            end_reason?: string;
            generation: number;
            group_id: string;
            id: string;
            interval: components["schemas"]["domain.EffectiveInterval"];
            role: components["schemas"]["domain.GroupRole"];
            user_id: string;
        };
        /** @enum {string} */
        "domain.GroupRole": "admin" | "member" | "owner";
        /** @enum {string} */
        "domain.GuestOSFamily": "linux" | "windows";
        /** @enum {string} */
        "domain.HealthState": "backlogged" | "failed" | "mismatch" | "ready" | "unknown" | "unreachable" | "unsynchronized";
        "domain.Host": {
            /** Format: date-time */
            address_verified_at?: string;
            architecture?: string;
            availability_zone_id: string;
            availability_zone_name: string;
            capabilities: components["schemas"]["domain.CapabilitySet"];
            capacity_limits: components["schemas"]["domain.HostCapacityLimits"];
            capacity_policy_revision: number;
            connected: boolean;
            /** Format: date-time */
            created_at: string;
            enabled: boolean;
            guest_timezone: string;
            host_key_fingerprint: string;
            host_key_state: components["schemas"]["domain.HostKeyState"];
            id: number;
            installation_id?: string;
            ksm: components["schemas"]["domain.HostKSMPolicy"];
            /** Format: date-time */
            last_seen_at?: string;
            lifecycle: components["schemas"]["domain.HostLifecycle"];
            maintenance: boolean;
            name: string;
            operating_system?: string;
            pending_host_key_fingerprint?: string;
            pending_ssh_address?: components["schemas"]["domain.SSHAddress"];
            profile: components["schemas"]["domain.NodeProfile"];
            provider_id: string;
            provider_profile: components["schemas"]["domain.ProviderProfile"];
            release_digest?: string;
            repository_support: components["schemas"]["domain.RepositorySupport"];
            ssh_address: string;
            ssh_port: number;
            traffic_policy: components["schemas"]["domain.TrafficPolicy"];
            traffic_policy_overrides: components["schemas"]["domain.HostTrafficPolicyOverrides"];
            traffic_policy_revision: number;
            traffic_policy_source_revision: number;
            /** Format: date-time */
            updated_at: string;
            version?: string;
            virtualization_defaults: components["schemas"]["domain.VirtualizationDefaults"];
            virtualization_defaults_revision: number;
            virtualization_defaults_source_revision: number;
            virtualization_overrides: components["schemas"]["domain.HostVirtualizationOverrides"];
        };
        "domain.HostCapacity": {
            boot_id: string;
            host_id: number;
            installation_id: string;
            /** Format: date-time */
            observed_at: string;
            physical_memory_bytes: components["schemas"]["domain.Bytes"];
            physical_vcpus: number;
            source_revision: string;
            zfs_arc?: components["schemas"]["domain.ZFSARC"];
        };
        "domain.HostCapacityLimits": {
            memory_bytes: components["schemas"]["domain.Bytes"];
            storage_bytes: components["schemas"]["domain.Bytes"];
            vcpus: number;
        };
        "domain.HostDefaultPublication": {
            following: number;
            pending: number;
            revision: components["schemas"]["domain.HostDefaultRevision"];
        };
        "domain.HostDefaultRevision": {
            /** Format: date-time */
            created_at: string;
            created_by: string;
            defaults: components["schemas"]["domain.HostSafeDefaults"];
            digest: string;
            host_id: number;
            id: string;
            number: number;
        };
        "domain.HostDefaultRolloutIssue": {
            error_code?: string;
            /** Format: date-time */
            occurred_at: string;
            operation_id: string;
            phase: string;
            server_id: string;
            server_name: string;
            state: components["schemas"]["domain.OperationState"];
        };
        "domain.HostDefaultState": {
            current?: components["schemas"]["domain.HostDefaultRevision"];
            failed: number;
            following: number;
            pending: number;
            rollout_issues: components["schemas"]["domain.HostDefaultRolloutIssue"][];
            uncertain: number;
        };
        "domain.HostHealth": {
            applied_host_state?: components["schemas"]["domain.AppliedHostStateSummary"];
            /** Format: date-time */
            checked_at: string;
            clock: components["schemas"]["domain.HealthState"];
            clock_offset_millis: number;
            control: components["schemas"]["domain.HealthState"];
            daemon: components["schemas"]["domain.HealthState"];
            driver: components["schemas"]["domain.HealthState"];
            free_state_bytes: components["schemas"]["domain.Bytes"];
            host_id: number;
            installation_id: string;
            ksm: components["schemas"]["domain.HostKSMStatus"];
            load_average?: components["schemas"]["domain.LoadAverage"];
            meter: components["schemas"]["domain.HealthState"];
            meter_backlog_bytes: components["schemas"]["domain.Bytes"];
            problem_code?: string;
        };
        /** @enum {string} */
        "domain.HostKeyState": "change_pending" | "confirmed" | "pending_confirmation" | "unprobed";
        "domain.HostKSMPolicy": {
            enabled: boolean;
            override: boolean | null;
            revision: number;
            source_revision: number;
        };
        "domain.HostKSMStatus": {
            enabled: boolean;
            problem_code?: string;
            running: boolean;
            supported: boolean;
        };
        /** @enum {string} */
        "domain.HostLifecycle": "enrolled" | "pending" | "removed";
        "domain.HostMeterStatus": {
            acknowledged_sequence: number;
            host_id: number;
            installation_id: string;
            integrity_events: components["schemas"]["domain.MeterIntegrityEvent"][];
            series: components["schemas"]["domain.MeterSeriesSummary"][];
            unresolved_gaps: components["schemas"]["domain.UsageGap"][];
        };
        "domain.HostQEMUDiskOverrides": {
            /** @enum {string} */
            bus?: "virtio" | "scsi" | "sata";
            /** @enum {string} */
            cache?: "none" | "writeback" | "writethrough" | "directsync" | "unsafe";
            discard?: boolean;
            /** @enum {string} */
            io?: "threads" | "native" | "io_uring";
            io_thread?: boolean;
            ssd?: boolean;
        };
        "domain.HostQEMUOverrides": {
            balloon?: boolean;
            cpu_type?: string;
            guest_agent?: boolean;
            /** @enum {string} */
            machine_family?: "q35" | "i440fx" | "virt";
            network_queues?: number;
            on_boot?: boolean;
            system_disk: components["schemas"]["domain.HostQEMUDiskOverrides"];
        };
        "domain.HostSafeDefaults": {
            on_boot: boolean;
            schema_version: number;
        };
        "domain.HostTrafficPolicyOverrides": {
            direction?: components["schemas"]["domain.TrafficDirection"];
            enforcement?: components["schemas"]["domain.TrafficEnforcement"];
            enforcement_rate_kbps?: number;
            schema_version: number;
            warning_thresholds_basis_points?: number[];
        };
        "domain.HostUsageSummary": {
            active_servers: number;
            active_sources: number;
            completeness: string;
            egress_bytes: components["schemas"]["domain.Bytes"];
            host_id: number;
            host_name: string;
            ingress_bytes: components["schemas"]["domain.Bytes"];
            /** Format: date-time */
            last_observed_at?: string;
            open_gaps: number;
            profile: components["schemas"]["domain.NodeProfile"];
            provider_name: string;
            /** Format: date-time */
            window_end: string;
            /** Format: date-time */
            window_start: string;
        };
        "domain.HostVirtualizationOverrides": {
            lxc: {
                on_boot?: boolean;
            };
            qemu: components["schemas"]["domain.HostQEMUOverrides"];
            schema_version: number;
        };
        "domain.ImageContract": {
            /** @constant */
            purpose: "install_media";
        } | {
            guest: {
                architecture: string;
                credential_user: string;
                /** @enum {string} */
                family: "linux" | "windows";
                firmware: {
                    secure_boot: boolean;
                    tpm_model?: string;
                    tpm_version?: string;
                    type: string;
                };
                generalized: boolean;
                guest_agent: boolean;
                hyper_v_features?: string[];
                initialization: {
                    data_source: string;
                    kind: string;
                };
                signed_virtio_drivers: boolean;
            };
            /** @constant */
            purpose: "provisioning";
        } | {
            /** Format: date-time */
            expires_at: string;
            guest: {
                architecture: string;
                credential_user: string;
                /** @enum {string} */
                family: "linux" | "windows";
                firmware: {
                    secure_boot: boolean;
                    tpm_model?: string;
                    tpm_version?: string;
                    type: string;
                };
                generalized: boolean;
                guest_agent: boolean;
                hyper_v_features?: string[];
                initialization: {
                    data_source: string;
                    kind: string;
                };
                signed_virtio_drivers: boolean;
            };
            /** @constant */
            purpose: "rescue";
        };
        "domain.ImageCopyTarget": {
            copy_id?: string;
            host_id?: number;
            host_name?: string;
            operation_id?: string;
            operation_state?: string;
            provider_id: string;
            provider_kind: components["schemas"]["domain.ProviderKind"];
            shared: boolean;
            state: string;
            storage: components["schemas"]["domain.StorageRef"];
            storage_name: string;
            sync_available: boolean;
            update_available?: boolean;
            /** Format: date-time */
            verified_at?: string;
        };
        /** @enum {string} */
        "domain.ImageLifecycle": "active" | "retired";
        "domain.ImageRevision": {
            contract: components["schemas"]["domain.ImageContract"];
            /** Format: date-time */
            created_at: string;
            created_by: string;
            digest: string;
            format: string;
            id: string;
            image_id: string;
            number: number;
            /** Format: date-time */
            retired_at?: string;
            size_bytes: components["schemas"]["domain.Bytes"];
        };
        "domain.InstallServerIntent": {
            image_id: string;
            ssh_key_ids?: string[];
            timezone?: string;
        };
        "domain.InterfaceChange": {
            name: string;
            spec?: components["schemas"]["domain.InterfaceConfiguration"];
        };
        "domain.InterfaceConfiguration": {
            addresses: string[];
            autostart: boolean;
            bond_mode?: string;
            gateway4?: string;
            gateway6?: string;
            ipv4_method: string;
            ipv6_method: string;
            kind: string;
            members: string[];
            mtu?: number;
            name: string;
            vlan_aware: boolean;
            vlan_id?: number;
            vlan_parent?: string;
        };
        /** @enum {string} */
        "domain.IPAllocationMode": "address" | "prefix_delegation";
        "domain.IPReservation": {
            /** Format: date-time */
            created_at: string;
            created_by: string;
            end: string;
            id: string;
            prefix_id: string;
            reason: string;
            /** Format: date-time */
            released_at?: string;
            start: string;
        };
        "domain.LoadAverage": {
            fifteen_minutes: number;
            five_minutes: number;
            one_minute: number;
        };
        "domain.LXCVirtualizationDefaults": {
            on_boot: boolean;
        };
        /** @enum {string} */
        "domain.MailDriver": "disabled" | "smtp" | "sendmail";
        "domain.MailPreference": {
            disabled_event_kinds: string[];
            locale: string;
            optional_event_kinds: string[];
            /** Format: date-time */
            updated_at?: string;
            user_id: string;
        };
        "domain.MailSettings": {
            driver: components["schemas"]["domain.MailDriver"];
            event_kinds: string[];
            from_email: string;
            from_name: string;
            has_password: boolean;
            host: string;
            port: number;
            supported_drivers: components["schemas"]["domain.MailDriver"][];
            supported_event_kinds: string[];
            tls_mode: components["schemas"]["domain.MailTLSMode"];
            /** Format: date-time */
            updated_at?: string;
            username: string;
        };
        "domain.MailTemplate": {
            body: string;
            event_kind: string;
            locale: string;
            name: string;
            overridden: boolean;
            required: boolean;
            subject: string;
            /** Format: date-time */
            updated_at?: string;
            variables: string[];
            version: number;
        };
        /** @enum {string} */
        "domain.MailTLSMode": "tls" | "none" | "starttls";
        "domain.Maintenance": {
            content: string;
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            ends_at?: string;
            /** Format: date-time */
            finished_at?: string;
            host_ids?: number[];
            id: string;
            impact: string;
            kind?: string;
            read_policy?: string;
            revision: number;
            server_ids?: string[];
            /** Format: date-time */
            started_at?: string;
            /** Format: date-time */
            starts_at?: string;
            state: string;
            title: string;
            /** Format: date-time */
            updated_at: string;
        };
        "domain.MaintenanceDelivery": {
            /** Format: date-time */
            created_at: string;
            error_code?: string;
            id: string;
            kind: string;
            revision: number;
            state: string;
            user_id: string;
            user_name: string;
        };
        "domain.MaintenanceRevision": {
            action: string;
            actor: components["schemas"]["domain.PrincipalRef"];
            content: string;
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            ends_at?: string;
            /** Format: date-time */
            finished_at?: string;
            host_ids?: number[];
            id: string;
            impact: string;
            kind?: string;
            read_policy?: string;
            revision: number;
            server_ids?: string[];
            /** Format: date-time */
            started_at?: string;
            /** Format: date-time */
            starts_at?: string;
            state: string;
            title: string;
            /** Format: date-time */
            updated_at: string;
        };
        "domain.MaintenanceServer": {
            name: string;
            owner_id: string;
            owner_name: string;
            server_id: string;
        };
        "domain.MaintenanceSpec": {
            content: string;
            /** Format: date-time */
            ends_at?: string;
            host_ids?: number[];
            impact: string;
            kind?: string;
            read_policy?: string;
            server_ids?: string[];
            /** Format: date-time */
            starts_at?: string;
            title: string;
        };
        "domain.MeterIntegrityEvent": {
            /** Format: date-time */
            detected_at: string;
            host_id: number;
            id: string;
            installation_id: string;
            reason: string;
            resolution?: string;
            /** Format: date-time */
            resolved_at?: string;
            /** Format: date-time */
            started_at: string;
        };
        "domain.MeterSeriesSummary": {
            counter_epoch: number;
            /** Format: date-time */
            ended_at?: string;
            /** Format: date-time */
            last_observed_at?: string;
            nic_id: string;
            problem?: string;
            server_id: string;
            server_name: string;
            source_id: string;
            /** Format: date-time */
            started_at: string;
            state: string;
        };
        "domain.MetricPoint": {
            average: components["schemas"]["domain.MetricValues"];
            maximum: components["schemas"]["domain.MetricValues"];
            /** Format: date-time */
            observed_at: string;
            samples: number;
        };
        /** @enum {string} */
        "domain.MetricResolution": "day" | "hour" | "raw";
        /** @enum {string} */
        "domain.MetricScope": "host" | "server";
        "domain.MetricSeries": {
            /** Format: date-time */
            from: string;
            points: components["schemas"]["domain.MetricPoint"][];
            resolution: components["schemas"]["domain.MetricResolution"];
            resource_id: string;
            scope: components["schemas"]["domain.MetricScope"];
            /** Format: date-time */
            to: string;
        };
        "domain.MetricValues": {
            cpu_basis_points: number;
            disk_read_bytes_per_second: number;
            disk_read_operations_per_second: number;
            disk_used_bytes: components["schemas"]["domain.Bytes"];
            disk_write_bytes_per_second: number;
            disk_write_operations_per_second: number;
            memory_used_bytes: components["schemas"]["domain.Bytes"];
            rx_bits_per_second: number;
            tx_bits_per_second: number;
        };
        "domain.NativeBalloonPolicy": {
            enabled: boolean;
            management: components["schemas"]["domain.NativeManagement"];
            minimum_bytes?: components["schemas"]["domain.Bytes"];
            targeting_policy: string;
        };
        "domain.NativeBindingRef": {
            domain_uuid: string;
        };
        /** @enum {string} */
        "domain.NativeBootDevice": "media" | "system_disk";
        "domain.NativeBootPolicy": {
            management: components["schemas"]["domain.NativeManagement"];
            order: components["schemas"]["domain.NativeBootDevice"][];
        };
        "domain.NativeConfig": {
            balloon: components["schemas"]["domain.NativeBalloonPolicy"];
            boot: components["schemas"]["domain.NativeBootPolicy"];
            console: components["schemas"]["domain.NativeConsolePolicy"];
            controllers?: components["schemas"]["domain.NativeController"][];
            cpu: components["schemas"]["domain.NativeCPUProfile"];
            description?: string;
            disks: components["schemas"]["domain.NativeDiskAttachment"][];
            firmware: components["schemas"]["domain.NativeFirmwarePolicy"];
            guest_agent: components["schemas"]["domain.NativeGuestAgentPolicy"];
            hyper_v: components["schemas"]["domain.NativeHyperVPolicy"];
            machine: components["schemas"]["domain.NativeMachineABI"];
            media?: components["schemas"]["domain.NativeMediaAttachment"][];
            name: string;
            nics: components["schemas"]["domain.NativeNICAttachment"][];
            on_boot: boolean;
            os_init: components["schemas"]["domain.NativeOSInitPolicy"];
            resources: components["schemas"]["domain.NativeResourceEnvelope"];
            schema_version: number;
            security: components["schemas"]["domain.NativeSecurityPolicy"];
            tags?: string[];
            unknown?: components["schemas"]["domain.NativeUnknownConfig"];
        };
        /** @enum {string} */
        "domain.NativeConfigDriftState": "drifted" | "in_sync" | "stale" | "unobserved";
        "domain.NativeConfigRevision": {
            binding_generation: number;
            config: components["schemas"]["domain.NativeConfig"];
            /** Format: date-time */
            created_at: string;
            created_by: string;
            digest: string;
            host_default_revision_id?: string;
            id: string;
            number: number;
            server_id: string;
            source: string;
            source_expression: components["schemas"]["domain.NativeSourceExpressionObservation"];
        };
        "domain.NativeConfigState": {
            committed: components["schemas"]["domain.NativeConfigRevision"];
            committed_provider_revision: string;
            configuration_authority: components["schemas"]["domain.NativeConfigurationAuthority"];
            drift: components["schemas"]["domain.NativeConfigDriftState"];
            /** Format: date-time */
            observed_at?: string;
            observed_provider_revision?: string;
            pending?: components["schemas"]["domain.NativeConfigRevision"];
            pending_base_provider_revision?: string;
            pending_base_revision_id?: string;
            tracking_policy: components["schemas"]["domain.NativeConfigTrackingPolicy"];
            /** Format: date-time */
            updated_at: string;
        };
        /** @enum {string} */
        "domain.NativeConfigTrackingPolicy": "follow_host_safe" | "pinned";
        /** @enum {string} */
        "domain.NativeConfigurationAuthority": "panel" | "provider";
        "domain.NativeConsolePolicy": {
            access: string;
            management: components["schemas"]["domain.NativeManagement"];
            protocol: string;
            video: string;
        };
        "domain.NativeController": {
            address?: string;
            index: number;
            io_thread?: number;
            management: components["schemas"]["domain.NativeManagement"];
            model?: string;
            type: string;
        };
        "domain.NativeCPUFeature": {
            name: string;
            policy?: string;
        };
        "domain.NativeCPUProfile": {
            features?: components["schemas"]["domain.NativeCPUFeature"][];
            management: components["schemas"]["domain.NativeManagement"];
            mode: string;
            model?: string;
            topology: components["schemas"]["domain.NativeCPUTopology"];
        };
        "domain.NativeCPUTopology": {
            clusters?: number;
            cores?: number;
            dies?: number;
            sockets?: number;
            threads?: number;
        };
        "domain.NativeDiskAttachment": {
            address?: string;
            bus: string;
            cache: string;
            device_index: number;
            discard: boolean;
            format: string;
            io: string;
            io_thread: boolean;
            management: components["schemas"]["domain.NativeManagement"];
            qos: components["schemas"]["domain.BlockIOPolicy"];
            read_only: boolean;
            role: string;
            serial?: string;
            ssd: boolean;
            target: string;
            volume_id: string;
        };
        "domain.NativeDiskPolicy": {
            /** @enum {string} */
            cache: "none" | "writeback" | "writethrough" | "directsync" | "unsafe";
            discard: boolean;
            /** @enum {string} */
            io: "threads" | "native" | "io_uring";
        };
        "domain.NativeFirmwarePolicy": {
            management: components["schemas"]["domain.NativeManagement"];
            nvram: boolean;
            secure_boot: boolean;
            tpm_model?: string;
            tpm_version?: string;
            type: string;
        };
        "domain.NativeGuestAgentPolicy": {
            enabled: boolean;
            management: components["schemas"]["domain.NativeManagement"];
        };
        "domain.NativeHostCPU": {
            architecture: string;
            features: string[];
            model: string;
            vendor?: string;
        };
        "domain.NativeHostOS": {
            id: string;
            version_id: string;
        };
        "domain.NativeHyperVPolicy": {
            enabled: boolean;
            features?: string[];
            management: components["schemas"]["domain.NativeManagement"];
        };
        "domain.NativeImportDiskMapping": {
            device: string;
            role: string;
        };
        "domain.NativeMachineABI": {
            architecture: string;
            machine: string;
            management: components["schemas"]["domain.NativeManagement"];
        };
        "domain.NativeMachineCapability": {
            architecture: string;
            backup: boolean;
            cpu_types: string[];
            default_cpu_type: string;
            disk_buses: string[];
            firmwares: string[];
            guest_agent_channel: boolean;
            host_model?: boolean;
            host_passthrough_migratable: boolean;
            io_threads: boolean;
            machine: string;
            maximum_migratable: boolean;
            maximum_vcpus: number;
            secure_boot: boolean;
            tpm_backends: string[];
            tpm_models: string[];
            tpm_versions: string[];
            vnc: boolean;
        };
        "domain.NativeManagement": {
            level: components["schemas"]["domain.NativeManagementLevel"];
            reason?: string;
        };
        /** @enum {string} */
        "domain.NativeManagementLevel": "canonical" | "compatible" | "preserved_only";
        "domain.NativeMediaAttachment": {
            address?: string;
            bus: string;
            device: string;
            format?: string;
            location_id?: string;
            management: components["schemas"]["domain.NativeManagement"];
            object_path?: string;
            source_kind: string;
        };
        "domain.NativeMigrationCapability": {
            live: boolean;
            transports: string[];
        };
        /** @enum {string} */
        "domain.NativeMigrationResolveDecision": "keep_destination" | "keep_source";
        "domain.NativeNICAttachment": {
            address?: string;
            bridge: string;
            device_index: number;
            filter_digest?: string;
            mac: string;
            management: components["schemas"]["domain.NativeManagement"];
            model: string;
            nic_id: string;
            rate: components["schemas"]["domain.NICRatePolicy"];
            target: string;
            virtfusion_policy_digest?: string;
            vlan_id?: number;
        };
        "domain.NativeNormalizationChange": {
            converter: components["schemas"]["domain.NativeNormalizationConverter"];
            disk_policy?: components["schemas"]["domain.NativeDiskPolicy"];
            evidence: components["schemas"]["domain.NativeNormalizationEvidence"][];
            image_format?: string;
            subject: string;
        };
        /** @enum {string} */
        "domain.NativeNormalizationConverter": "console_proxy" | "disk_policy" | "image_format" | "nic_security_policy" | "stable_nic_target" | "configuration_takeover";
        /** @enum {string} */
        "domain.NativeNormalizationDowntime": "clean_stop" | "none";
        "domain.NativeNormalizationEvidence": {
            digest: string;
            kind: components["schemas"]["domain.NativeNormalizationEvidenceKind"];
            subject: string;
        };
        /** @enum {string} */
        "domain.NativeNormalizationEvidenceKind": "console_loopback_verified" | "dynamic_nic_target_verified" | "host_capability_exact" | "nic_security_policy_exact" | "provider_config_exact" | "storage_qualification_exact" | "volume_manifest_exact";
        /** @enum {string} */
        "domain.NativeNormalizationMode": "normalize" | "takeover";
        "domain.NativeNormalizationPlan": {
            after: components["schemas"]["domain.NativeConfig"];
            base_config_digest: string;
            base_provider_digest: string;
            base_revision_id: string;
            before: components["schemas"]["domain.NativeConfig"];
            binding_generation: number;
            changes: components["schemas"]["domain.NativeNormalizationChange"][];
            /** Format: date-time */
            created_at: string;
            created_by: string;
            digest: string;
            /** Format: date-time */
            expires_at: string;
            host_capability_digest: string;
            host_id: number;
            id: string;
            meter_boundary: boolean;
            mode: components["schemas"]["domain.NativeNormalizationMode"];
            operation_id?: string;
            required_downtime: components["schemas"]["domain.NativeNormalizationDowntime"];
            rollback: components["schemas"]["domain.NativeNormalizationRollback"];
            server_id: string;
            state: components["schemas"]["domain.NativeNormalizationPlanState"];
            validation: components["schemas"]["domain.NativeNormalizationValidation"];
            volumes?: components["schemas"]["domain.NativeNormalizationVolume"][];
        };
        /** @enum {string} */
        "domain.NativeNormalizationPlanState": "applied" | "expired" | "prepared" | "submitted";
        "domain.NativeNormalizationRollback": {
            artifact_set_digest?: string;
            config_digest: string;
            config_revision_id: string;
            provider_digest: string;
        };
        "domain.NativeNormalizationSelection": {
            disk_policy?: components["schemas"]["domain.NativeDiskPolicy"];
            image_format?: string;
            mode?: components["schemas"]["domain.NativeNormalizationMode"];
        };
        /** @enum {string} */
        "domain.NativeNormalizationValidation": "provider_readback" | "volume_digest";
        "domain.NativeNormalizationVolume": {
            location_id: string;
            manifest_digest: string;
            source_format: string;
            source_object_path: string;
            target_format: string;
            target_object_path: string;
            virtual_bytes: components["schemas"]["domain.Bytes"];
            volume_id: string;
        };
        "domain.NativeOSInitPolicy": {
            data_source: string;
            kind: string;
            management: components["schemas"]["domain.NativeManagement"];
        };
        "domain.NativeResourceEnvelope": {
            management: components["schemas"]["domain.NativeManagement"];
            memory_bytes: components["schemas"]["domain.Bytes"];
            memory_maximum_bytes: components["schemas"]["domain.Bytes"];
            vcpus: number;
            vcpus_maximum: number;
        };
        "domain.NativeSecurityPolicy": {
            isolation: string;
            management: components["schemas"]["domain.NativeManagement"];
            nic_policy: string;
        };
        "domain.NativeSourceExpressionObservation": {
            evidence_digest?: string;
            state: components["schemas"]["domain.NativeSourceExpressionState"];
        };
        /** @enum {string} */
        "domain.NativeSourceExpressionState": "platform_explicit" | "trusted_import" | "source_expression_unavailable";
        "domain.NativeUnknownConfig": {
            artifact_set_digest: string;
            management: components["schemas"]["domain.NativeManagement"];
        };
        "domain.Network": {
            capabilities: components["schemas"]["domain.NetworkCapabilities"];
            counts_toward_allowance: boolean;
            /** Format: date-time */
            created_at: string;
            dns: string[];
            id: string;
            kind: components["schemas"]["domain.NetworkKind"];
            lifecycle: components["schemas"]["domain.ResourceLifecycle"];
            name: string;
            provider_id: string;
            reverse_dns_provider_id?: string;
            topology: components["schemas"]["domain.NetworkTopology"];
            /** Format: date-time */
            updated_at: string;
            vlan_id?: number;
        };
        "domain.NetworkAttachmentSpec": {
            firewall: boolean;
            ipv4_prefix_id?: string;
            ipv6_delegation_prefix_id?: string;
            ipv6_prefix_id?: string;
            network_id: string;
            rate: components["schemas"]["domain.NICRatePolicy"];
        };
        "domain.NetworkCapabilities": {
            anti_spoofing: boolean;
            firewall: boolean;
            metering: boolean;
            migration: boolean;
        };
        "domain.NetworkConfiguration": {
            can_apply: boolean;
            interfaces: components["schemas"]["domain.InterfaceConfiguration"][];
            problem?: string;
            revision: string;
        };
        "domain.NetworkConfigurationChange": {
            base_revision: string;
            changes: components["schemas"]["domain.InterfaceChange"][];
        };
        "domain.NetworkHostBinding": {
            host_id: number;
            network_id: string;
            target: components["schemas"]["domain.NetworkHostTarget"];
            /** Format: date-time */
            verified_at: string;
        };
        "domain.NetworkHostTarget": {
            bridge_name: string;
            revision: string;
        };
        "domain.NetworkIPRange": {
            /** Format: date-time */
            created_at: string;
            end: string;
            id: string;
            prefix_id: string;
            start: string;
        };
        /** @enum {string} */
        "domain.NetworkKind": "management" | "private" | "public" | "transfer";
        "domain.NetworkPrefix": {
            address_assignment_mode: components["schemas"]["domain.AddressAssignmentMode"];
            allocation_mode: components["schemas"]["domain.IPAllocationMode"];
            availability_zone_id: string;
            /** Format: date-time */
            created_at: string;
            delegated_prefix_length?: number;
            family: number;
            gateway: string;
            id: string;
            network_id: string;
            prefix: string;
            ranges: components["schemas"]["domain.NetworkIPRange"][];
            reservations: components["schemas"]["domain.IPReservation"][];
        };
        /** @enum {string} */
        "domain.NetworkTopology": "bridge" | "routed" | "vlan_trunk";
        "domain.NICDenyRule": {
            destination_port_from?: number;
            destination_port_to?: number;
            destination_prefix?: string;
            direction: components["schemas"]["domain.NICPolicyDirection"];
            /** Format: date-time */
            expires_at?: string;
            family: components["schemas"]["domain.NICPolicyFamily"];
            protocol: components["schemas"]["domain.NICPolicyProtocol"];
            source_port_from?: number;
            source_port_to?: number;
            source_prefix?: string;
        };
        "domain.NICEntitlement": {
            ipv4_24_units?: number;
            ipv4_addresses: number;
            ipv6_optional?: boolean;
            ipv6_prefix_length?: number;
        };
        "domain.NICFirewallHit": {
            action: components["schemas"]["domain.NICPolicyAction"];
            bytes: components["schemas"]["domain.Bytes"];
            layer?: string;
            match: components["schemas"]["domain.NICRuleMatch"];
            packets: string;
            priority?: number;
        };
        "domain.NICFirewallRule": {
            action: components["schemas"]["domain.NICPolicyAction"];
            destination_port_from?: number;
            destination_port_to?: number;
            destination_prefix?: string;
            direction: components["schemas"]["domain.NICPolicyDirection"];
            family: components["schemas"]["domain.NICPolicyFamily"];
            priority: number;
            protocol: components["schemas"]["domain.NICPolicyProtocol"];
            source_port_from?: number;
            source_port_to?: number;
            source_prefix?: string;
        };
        "domain.NICFirewallRules": {
            enabled?: boolean;
            pending?: boolean;
            rules: components["schemas"]["domain.NICFirewallRule"][];
            sequence: number;
        };
        "domain.NICFirewallStatus": {
            applied: boolean;
            generation: number;
            hits: components["schemas"]["domain.NICFirewallHit"][];
        };
        /** @enum {string} */
        "domain.NICPolicyAction": "allow" | "deny";
        /** @enum {string} */
        "domain.NICPolicyDirection": "egress" | "ingress";
        /** @enum {string} */
        "domain.NICPolicyFamily": "ipv4" | "ipv6";
        /** @enum {string} */
        "domain.NICPolicyProtocol": "any" | "icmp" | "icmpv6" | "tcp" | "udp";
        "domain.NICRate": {
            average_bps?: components["schemas"]["domain.Bytes"];
            burst_bytes?: components["schemas"]["domain.Bytes"];
            peak_bps?: components["schemas"]["domain.Bytes"];
        };
        "domain.NICRatePolicy": {
            egress: components["schemas"]["domain.NICRate"];
            ingress: components["schemas"]["domain.NICRate"];
            queues?: number;
        };
        "domain.NICRuleMatch": {
            destination_port_from?: number;
            destination_port_to?: number;
            destination_prefix?: string;
            direction: components["schemas"]["domain.NICPolicyDirection"];
            family: components["schemas"]["domain.NICPolicyFamily"];
            protocol: components["schemas"]["domain.NICPolicyProtocol"];
            source_port_from?: number;
            source_port_to?: number;
            source_prefix?: string;
        };
        /** @enum {string} */
        "domain.NodeProfile": "native_qemu" | "pve";
        /** @enum {string} */
        "domain.ObjectEndpointCredentialKind": "none" | "s3_access_key" | "ssh_private_key" | "username_password";
        /** @enum {string} */
        "domain.ObjectEndpointDriver": "ftps" | "local_mount" | "rsync_ssh" | "s3_compatible" | "sftp" | "https_webdav";
        "domain.ObjectEndpointRevision": {
            credential_kind: components["schemas"]["domain.ObjectEndpointCredentialKind"];
            credential_present: boolean;
            endpoint_id: string;
            id: string;
            number: number;
            /** Format: date-time */
            published_at: string;
            published_by: string;
            spec: components["schemas"]["domain.ObjectEndpointSpec"];
        };
        "domain.ObjectEndpointSpec": {
            /** @constant */
            driver: "local_mount";
            local_mount: {
                host_id: number;
                storage_location_id: string;
            };
            policy: {
                /** Format: uint64-decimal */
                bandwidth_limit_bps: `${bigint}`;
                connect_timeout_seconds: number;
                io_timeout_seconds: number;
                max_concurrent: number;
                /** Format: uint64-decimal */
                max_object_bytes: `${bigint}`;
            };
        } | {
            /** @constant */
            driver: "https_webdav";
            https_webdav: {
                ca_pem: string;
                host: string;
                port: number;
                root: string;
            };
            policy: {
                /** Format: uint64-decimal */
                bandwidth_limit_bps: `${bigint}`;
                connect_timeout_seconds: number;
                io_timeout_seconds: number;
                max_concurrent: number;
                /** Format: uint64-decimal */
                max_object_bytes: `${bigint}`;
            };
        } | {
            /** @constant */
            driver: "sftp";
            policy: {
                /** Format: uint64-decimal */
                bandwidth_limit_bps: `${bigint}`;
                connect_timeout_seconds: number;
                io_timeout_seconds: number;
                max_concurrent: number;
                /** Format: uint64-decimal */
                max_object_bytes: `${bigint}`;
            };
            sftp: {
                host: string;
                host_key: string;
                port: number;
                root: string;
            };
        } | {
            /** @constant */
            driver: "ftps";
            ftps: {
                ca_pem: string;
                host: string;
                port: number;
                root: string;
                /** @enum {string} */
                tls_mode: "explicit" | "implicit";
            };
            policy: {
                /** Format: uint64-decimal */
                bandwidth_limit_bps: `${bigint}`;
                connect_timeout_seconds: number;
                io_timeout_seconds: number;
                max_concurrent: number;
                /** Format: uint64-decimal */
                max_object_bytes: `${bigint}`;
            };
        } | {
            /** @constant */
            driver: "s3_compatible";
            policy: {
                /** Format: uint64-decimal */
                bandwidth_limit_bps: `${bigint}`;
                connect_timeout_seconds: number;
                io_timeout_seconds: number;
                max_concurrent: number;
                /** Format: uint64-decimal */
                max_object_bytes: `${bigint}`;
            };
            s3_compatible: {
                bucket: string;
                ca_pem: string;
                host: string;
                path_style: boolean;
                port: number;
                prefix: string;
                region: string;
            };
        } | {
            /** @constant */
            driver: "rsync_ssh";
            policy: {
                /** Format: uint64-decimal */
                bandwidth_limit_bps: `${bigint}`;
                connect_timeout_seconds: number;
                io_timeout_seconds: number;
                max_concurrent: number;
                /** Format: uint64-decimal */
                max_object_bytes: `${bigint}`;
            };
            rsync_ssh: {
                host: string;
                host_key: string;
                port: number;
                root: string;
            };
        };
        "domain.ObjectEndpointView": {
            /** Format: date-time */
            created_at: string;
            id: string;
            latest_revision: components["schemas"]["domain.ObjectEndpointRevision"];
            lifecycle: components["schemas"]["domain.ResourceLifecycle"];
            name: string;
            /** Format: date-time */
            updated_at: string;
        };
        "domain.Operation": {
            actor: components["schemas"]["domain.PrincipalRef"];
            attention?: string;
            binding_generation?: number;
            cancellation_allowed: boolean;
            /** Format: date-time */
            created_at: string;
            dispatch_count: number;
            error_code?: string;
            error_message?: string;
            /** Format: date-time */
            finished_at?: string;
            id: string;
            input: unknown;
            input_digest: string;
            phase: string;
            provider_task_ref?: string;
            resources: components["schemas"]["domain.ResourceRef"][];
            retry_allowed: boolean;
            retry_of?: string;
            /** Format: date-time */
            started_at?: string;
            state: components["schemas"]["domain.OperationState"];
            type: components["schemas"]["domain.OperationType"];
        };
        /** @enum {string} */
        "domain.OperationSecretPurpose": "backup_repository_key" | "cloud_init" | "console" | "image_source" | "initial_credential" | "password_reset" | "rescue_credential";
        /** @enum {string} */
        "domain.OperationState": "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
        /** @enum {string} */
        "domain.OperationType": "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
        "domain.Plan": {
            /** Format: date-time */
            created_at: string;
            id: string;
            lifecycle: components["schemas"]["domain.PlanLifecycle"];
            name: string;
            /** Format: date-time */
            updated_at: string;
        };
        "domain.PlanDraft": {
            plan_id: string;
            revision: number;
            spec: components["schemas"]["domain.PlanSpec"];
            /** Format: date-time */
            updated_at: string;
            updated_by: string;
        };
        /** @enum {string} */
        "domain.PlanLifecycle": "active" | "retired";
        "domain.PlanMediaPolicy": {
            allowed_image_ids: string[];
        };
        "domain.PlanRevision": {
            id: string;
            number: number;
            plan_id: string;
            /** Format: date-time */
            published_at: string;
            /** Format: date-time */
            retired_at?: string;
            spec: components["schemas"]["domain.PlanSpec"];
        };
        "domain.PlanSpec": {
            availability_zone_ids?: string[];
            media: components["schemas"]["domain.PlanMediaPolicy"];
            networks: components["schemas"]["domain.NICEntitlement"][];
            qos: components["schemas"]["domain.QoSLimits"];
            resources: components["schemas"]["domain.ResourceLimits"];
            self_service: components["schemas"]["domain.SelfServicePolicy"];
            system_images: components["schemas"]["domain.PlanSystemImages"];
            traffic: components["schemas"]["domain.PlanTrafficPolicy"];
        };
        "domain.PlanSystemImages": {
            allowed_image_ids: string[];
        };
        "domain.PlanTrafficPolicy": {
            cycle_months: number;
            included_bytes: components["schemas"]["domain.Bytes"];
        };
        "domain.PlatformStatus": {
            controller_epoch: number;
            credential_key_version: number;
            database: components["schemas"]["domain.DatabaseStatus"];
            instance_id: string;
            mode: string;
            release_digest: string;
            release_version: string;
            restore_epoch: number;
            takeover_required: boolean;
            /** Format: date-time */
            updated_at: string;
        };
        /** @enum {string} */
        "domain.PowerState": "paused" | "running" | "stopped" | "unknown";
        /** @enum {string} */
        "domain.PrincipalKind": "api_token" | "system" | "user";
        "domain.PrincipalRef": {
            id: string;
            kind: components["schemas"]["domain.PrincipalKind"];
            /** @enum {string} */
            role: "administrator" | "operator" | "support" | "user" | "viewer" | "";
        };
        "domain.Provider": {
            capabilities: components["schemas"]["domain.CapabilitySet"];
            /** Format: date-time */
            created_at: string;
            id: string;
            kind: components["schemas"]["domain.ProviderKind"];
            /** Format: date-time */
            last_synced_at?: string;
            name: string;
            profile: components["schemas"]["domain.ProviderProfile"];
            state: components["schemas"]["domain.ProviderState"];
            /** Format: date-time */
            updated_at: string;
        };
        /** @enum {string} */
        "domain.ProviderKind": "native_qemu" | "pve";
        /** @enum {string} */
        "domain.ProviderProfile": "native_qemu" | "pve" | "virtfusion";
        /** @enum {string} */
        "domain.ProviderState": "active" | "conflict" | "disabled" | "draining" | "removed";
        "domain.ProvisioningProfile": {
            /** Format: date-time */
            created_at: string;
            id: string;
            lifecycle: components["schemas"]["domain.ProvisioningProfileLifecycle"];
            name: string;
            /** Format: date-time */
            updated_at: string;
        };
        "domain.ProvisioningProfileDraft": {
            profile_id: string;
            revision: number;
            spec: components["schemas"]["domain.ProvisioningProfileSpec"];
            /** Format: date-time */
            updated_at: string;
            updated_by: string;
        };
        /** @enum {string} */
        "domain.ProvisioningProfileLifecycle": "active" | "retired";
        "domain.ProvisioningProfileRevision": {
            id: string;
            number: number;
            profile_id: string;
            /** Format: date-time */
            published_at: string;
            /** Format: date-time */
            retired_at?: string;
            spec: components["schemas"]["domain.ProvisioningProfileSpec"];
        };
        "domain.ProvisioningProfileSpec": {
            data_disks?: {
                qos: {
                    /** Format: uint64-decimal */
                    read_bps?: `${bigint}`;
                    read_iops?: number;
                    /** Format: uint64-decimal */
                    write_bps?: `${bigint}`;
                    write_iops?: number;
                };
                /** Format: uint64-decimal */
                size_bytes: `${bigint}`;
            }[];
            image_revision_id: string;
            networks: {
                firewall: boolean;
                ipv4_prefix_id?: string;
                ipv6_delegation_prefix_id?: string;
                ipv6_prefix_id?: string;
                network_id: string;
                rate: {
                    egress: {
                        /** Format: uint64-decimal */
                        average_bps?: `${bigint}`;
                        /** Format: uint64-decimal */
                        burst_bytes?: `${bigint}`;
                        /** Format: uint64-decimal */
                        peak_bps?: `${bigint}`;
                    };
                    ingress: {
                        /** Format: uint64-decimal */
                        average_bps?: `${bigint}`;
                        /** Format: uint64-decimal */
                        burst_bytes?: `${bigint}`;
                        /** Format: uint64-decimal */
                        peak_bps?: `${bigint}`;
                    };
                    queues?: number;
                };
            }[];
            /** @constant */
            provider_kind: "pve";
            server: {
                /** @constant */
                kind: "pve_qemu";
                pve_qemu: {
                    hardware?: {
                        balloon: boolean;
                        /** @enum {string} */
                        machine_family: "q35" | "i440fx" | "virt";
                        system_disk: {
                            /** @enum {string} */
                            bus: "virtio" | "scsi" | "sata";
                            /** @enum {string} */
                            cache: "none" | "writeback" | "writethrough" | "directsync" | "unsafe";
                            discard: boolean;
                            /** @enum {string} */
                            io: "threads" | "native" | "io_uring";
                            io_thread: boolean;
                            ssd: boolean;
                        };
                    };
                    qemu: {
                        cpu_type: string;
                        description?: string;
                        guest_agent: boolean;
                        /** Format: uint64-decimal */
                        memory_bytes: `${bigint}`;
                        on_boot: boolean;
                        tags?: string[];
                        vcpus: number;
                    };
                };
            } | {
                /** @constant */
                kind: "pve_lxc";
                pve_lxc: {
                    cores: number;
                    description?: string;
                    /** Format: uint64-decimal */
                    memory_bytes: `${bigint}`;
                    on_boot: boolean;
                    /** Format: uint64-decimal */
                    swap_bytes: `${bigint}`;
                    tags?: string[];
                };
            };
            storage_pool_id: string;
            system_disk_qos: {
                /** Format: uint64-decimal */
                read_bps?: `${bigint}`;
                read_iops?: number;
                /** Format: uint64-decimal */
                write_bps?: `${bigint}`;
                write_iops?: number;
            };
            /** Format: uint64-decimal */
            system_disk_size: `${bigint}`;
        } | {
            data_disks?: {
                qos: {
                    /** Format: uint64-decimal */
                    read_bps?: `${bigint}`;
                    read_iops?: number;
                    /** Format: uint64-decimal */
                    write_bps?: `${bigint}`;
                    write_iops?: number;
                };
                /** Format: uint64-decimal */
                size_bytes: `${bigint}`;
            }[];
            image_revision_id: string;
            networks: {
                firewall: boolean;
                ipv4_prefix_id?: string;
                ipv6_delegation_prefix_id?: string;
                ipv6_prefix_id?: string;
                network_id: string;
                rate: {
                    egress: {
                        /** Format: uint64-decimal */
                        average_bps?: `${bigint}`;
                        /** Format: uint64-decimal */
                        burst_bytes?: `${bigint}`;
                        /** Format: uint64-decimal */
                        peak_bps?: `${bigint}`;
                    };
                    ingress: {
                        /** Format: uint64-decimal */
                        average_bps?: `${bigint}`;
                        /** Format: uint64-decimal */
                        burst_bytes?: `${bigint}`;
                        /** Format: uint64-decimal */
                        peak_bps?: `${bigint}`;
                    };
                    queues?: number;
                };
            }[];
            /** @constant */
            provider_kind: "native_qemu";
            server: {
                /** @constant */
                kind: "native_qemu";
                native_qemu: {
                    architecture: string;
                    boot_order: ("media" | "system_disk")[];
                    hardware: {
                        balloon: boolean;
                        /** @enum {string} */
                        machine_family: "q35" | "i440fx" | "virt";
                        system_disk: {
                            /** @enum {string} */
                            bus: "virtio" | "scsi" | "sata";
                            /** @enum {string} */
                            cache: "none" | "writeback" | "writethrough" | "directsync" | "unsafe";
                            discard: boolean;
                            /** @enum {string} */
                            io: "threads" | "native" | "io_uring";
                            io_thread: boolean;
                            ssd: boolean;
                        };
                    };
                    machine: string;
                    qemu: {
                        cpu_type: string;
                        description?: string;
                        guest_agent: boolean;
                        /** Format: uint64-decimal */
                        memory_bytes: `${bigint}`;
                        on_boot: boolean;
                        tags?: string[];
                        vcpus: number;
                    };
                };
            };
            storage_location_id: string;
            system_disk_qos: {
                /** Format: uint64-decimal */
                read_bps?: `${bigint}`;
                read_iops?: number;
                /** Format: uint64-decimal */
                write_bps?: `${bigint}`;
                write_iops?: number;
            };
            /** Format: uint64-decimal */
            system_disk_size: `${bigint}`;
        };
        "domain.PVEBindingRef": {
            guest_type: components["schemas"]["domain.PVEGuestType"];
            vmid: number;
        };
        /** @enum {string} */
        "domain.PVEGuestType": "lxc" | "qemu";
        "domain.PVEImportNetworkMapping": {
            device_index: number;
            network_id: string;
        };
        "domain.PVEImportStorageMapping": {
            device: string;
            pool_id: string;
        };
        "domain.QEMUDefaults": {
            balloon: boolean;
            cpu_type: string;
            guest_agent: boolean;
            /** @enum {string} */
            machine_family: "q35" | "i440fx" | "virt";
            network_queues: number;
            on_boot: boolean;
            system_disk: components["schemas"]["domain.QEMUDiskPolicy"];
        };
        "domain.QEMUDiskPolicy": {
            /** @enum {string} */
            bus: "virtio" | "scsi" | "sata";
            /** @enum {string} */
            cache: "none" | "writeback" | "writethrough" | "directsync" | "unsafe";
            discard: boolean;
            /** @enum {string} */
            io: "threads" | "native" | "io_uring";
            io_thread: boolean;
            ssd: boolean;
        };
        "domain.QEMUHardwarePolicy": {
            balloon: boolean;
            /** @enum {string} */
            machine_family: "q35" | "i440fx" | "virt";
            system_disk: components["schemas"]["domain.QEMUDiskPolicy"];
        };
        "domain.QoSLimits": {
            block_io: components["schemas"]["domain.BlockIOPolicy"];
            nic: components["schemas"]["domain.NICRatePolicy"];
        };
        "domain.QueueEvent": {
            aggregate_id: string;
            aggregate_kind: string;
            /** Format: date-time */
            created_at: string;
            /** Format: date-time */
            delivered_at?: string;
            id: string;
            kind: string;
            state: components["schemas"]["domain.QueueEventState"];
        };
        /** @enum {string} */
        "domain.QueueEventState": "delivered" | "delivering" | "failed" | "pending";
        "domain.RepositorySupport": {
            object_drivers: components["schemas"]["domain.ObjectEndpointDriver"][];
            pbs: boolean;
        };
        "domain.RescueImageOption": {
            /** Format: date-time */
            expires_at: string;
            family: components["schemas"]["domain.GuestOSFamily"];
            image_id: string;
            image_name: string;
            revision: number;
            revision_id: string;
        };
        /** @enum {string} */
        "domain.ResourceKind": "authentication" | "availability_zone" | "backend" | "backup" | "backup_plan" | "backup_plan_revision" | "backup_repository" | "catalog_image" | "group" | "group_membership" | "host" | "host_network" | "image_revision" | "image_subscription" | "live_migration_session" | "maintenance" | "media_assignment" | "migration_retention" | "nic_policy" | "network" | "network_interface" | "object_endpoint" | "plan" | "plan_revision" | "provisioning_profile" | "profile_revision" | "provider" | "release" | "rescue_session" | "reverse_dns_provider" | "reverse_dns_record" | "server" | "server_delegation" | "storage_location" | "storage_pool" | "system_setting" | "usage_cycle" | "usage_ledger" | "user" | "volume";
        /** @enum {string} */
        "domain.ResourceLifecycle": "active" | "disabled" | "retired";
        "domain.ResourceLimits": {
            memory_bytes: components["schemas"]["domain.Bytes"];
            nics: number;
            storage_bytes: components["schemas"]["domain.Bytes"];
            vcpus: number;
        };
        "domain.ResourceRef": {
            id: string;
            kind: components["schemas"]["domain.ResourceKind"];
        };
        "domain.ReverseDNSProvider": {
            algorithm: string;
            approval_required: boolean;
            /** Format: date-time */
            created_at: string;
            credential_present: boolean;
            id: string;
            key_name: string;
            lifecycle: string;
            name: string;
            server: string;
            timeout_seconds: number;
            ttl: number;
            /** Format: date-time */
            updated_at: string;
            zone: string;
        };
        "domain.ReverseDNSRecord": {
            address: string;
            /** Format: date-time */
            applied_at?: string;
            assignment_id: string;
            /** Format: date-time */
            attempted_at?: string;
            error_code?: string;
            generation: number;
            hostname: string;
            id: string;
            nic_id: string;
            provider_id: string;
            /** Format: date-time */
            requested_at: string;
            requested_by: string;
            requested_by_name: string;
            review_reason?: string;
            /** Format: date-time */
            reviewed_at?: string;
            reviewed_by?: string;
            server_id: string;
            server_name: string;
            state: components["schemas"]["domain.ReverseDNSState"];
        };
        /** @enum {string} */
        "domain.ReverseDNSState": "applied" | "applying" | "failed" | "pending" | "rejected" | "superseded";
        /** @enum {string} */
        "domain.Role": "administrator" | "operator" | "support" | "user" | "viewer";
        "domain.SelfServicePolicy": {
            console: boolean;
            destructive_lock: boolean;
            firewall?: boolean;
            media: boolean;
            network: boolean;
            password_reset: boolean;
            power_off: boolean;
            reinstall: boolean;
            rescue: boolean;
            reverse_dns: boolean;
            shutdown: boolean;
            start: boolean;
            storage: boolean;
            usage_visible: boolean;
        };
        "domain.Server": {
            administrative_state: components["schemas"]["domain.AdministrativeState"];
            availability_zone_id: string;
            /** Format: date-time */
            created_at: string;
            created_at_source: components["schemas"]["domain.ServerCreatedAtSource"];
            /** Format: date-time */
            deleted_at?: string;
            destructive_lock: boolean;
            id: string;
            kind: components["schemas"]["domain.ServerKind"];
            lifecycle: components["schemas"]["domain.ServerLifecycle"];
            name: string;
            number: number;
            suspended: boolean;
            tombstone_reason?: string;
            /** Format: date-time */
            updated_at: string;
        };
        "domain.ServerAssignment": {
            actor_id: string;
            id: string;
            interval: components["schemas"]["domain.EffectiveInterval"];
            owner_id: string;
            reason?: string;
            server_id: string;
        };
        "domain.ServerBackupPlanAssignment": {
            actor_id: string;
            backup_plan_revision_id: string;
            id: string;
            interval: components["schemas"]["domain.EffectiveInterval"];
            reason?: string;
            server_id: string;
        };
        "domain.ServerConfiguration": {
            binding_generation: number;
            /** Format: date-time */
            captured_at: string;
            current: components["schemas"]["domain.ServerConfigurationValue"];
            ha_state?: string;
            pending_fields?: string[];
            provider_lock?: string;
            provider_revision: string;
            revision: string;
            server_id: string;
        };
        "domain.ServerConfigurationChange": {
            current_provider_revision: string;
            current_revision: string;
            desired: components["schemas"]["domain.ServerConfigurationValue"];
            expected_pending_id?: string;
            plan_digest: string;
        };
        "domain.ServerConfigurationPlan": {
            binding_generation: number;
            /** Format: date-time */
            captured_at: string;
            changes: components["schemas"]["domain.ConfigurationChange"][];
            current: components["schemas"]["domain.ServerConfigurationValue"];
            current_provider_revision: string;
            current_revision: string;
            definition_rebuild: boolean;
            desired: components["schemas"]["domain.ServerConfigurationValue"];
            digest: string;
            effect: components["schemas"]["domain.ConfigurationEffect"];
            reservation: components["schemas"]["domain.ConfigurationReservation"];
            server_id: string;
        };
        "domain.ServerConfigurationValue": {
            pve: {
                /** @constant */
                kind: "pve_qemu";
                name: string;
                pve_qemu: {
                    hardware?: {
                        balloon: boolean;
                        /** @enum {string} */
                        machine_family: "q35" | "i440fx" | "virt";
                        system_disk: {
                            /** @enum {string} */
                            bus: "virtio" | "scsi" | "sata";
                            /** @enum {string} */
                            cache: "none" | "writeback" | "writethrough" | "directsync" | "unsafe";
                            discard: boolean;
                            /** @enum {string} */
                            io: "threads" | "native" | "io_uring";
                            io_thread: boolean;
                            ssd: boolean;
                        };
                    };
                    qemu: {
                        cpu_type: string;
                        description?: string;
                        guest_agent: boolean;
                        /** Format: uint64-decimal */
                        memory_bytes: `${bigint}`;
                        on_boot: boolean;
                        tags?: string[];
                        vcpus: number;
                    };
                };
            } | {
                /** @constant */
                kind: "pve_lxc";
                name: string;
                pve_lxc: {
                    cores: number;
                    description?: string;
                    /** Format: uint64-decimal */
                    memory_bytes: `${bigint}`;
                    on_boot: boolean;
                    /** Format: uint64-decimal */
                    swap_bytes: `${bigint}`;
                    tags?: string[];
                };
            };
        } | {
            native: {
                balloon: {
                    enabled: boolean;
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                    /** Format: uint64-decimal */
                    minimum_bytes?: `${bigint}`;
                    targeting_policy: string;
                };
                boot: {
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                    order: ("media" | "system_disk")[];
                };
                console: {
                    access: string;
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                    protocol: string;
                    video: string;
                };
                controllers?: {
                    address?: string;
                    index: number;
                    io_thread?: number;
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                    model?: string;
                    type: string;
                }[];
                cpu: {
                    features?: {
                        name: string;
                        policy?: string;
                    }[];
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                    mode: string;
                    model?: string;
                    topology: {
                        clusters?: number;
                        cores?: number;
                        dies?: number;
                        sockets?: number;
                        threads?: number;
                    };
                };
                description?: string;
                disks: {
                    address?: string;
                    bus: string;
                    cache: string;
                    device_index: number;
                    discard: boolean;
                    format: string;
                    io: string;
                    io_thread: boolean;
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                    qos: {
                        /** Format: uint64-decimal */
                        read_bps?: `${bigint}`;
                        read_iops?: number;
                        /** Format: uint64-decimal */
                        write_bps?: `${bigint}`;
                        write_iops?: number;
                    };
                    read_only: boolean;
                    role: string;
                    serial?: string;
                    ssd: boolean;
                    target: string;
                    volume_id: string;
                }[];
                firmware: {
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                    nvram: boolean;
                    secure_boot: boolean;
                    tpm_model?: string;
                    tpm_version?: string;
                    type: string;
                };
                guest_agent: {
                    enabled: boolean;
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                };
                hyper_v: {
                    enabled: boolean;
                    features?: string[];
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                };
                machine: {
                    architecture: string;
                    machine: string;
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                };
                media?: {
                    address?: string;
                    bus: string;
                    device: string;
                    format?: string;
                    location_id?: string;
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                    object_path?: string;
                    source_kind: string;
                }[];
                name: string;
                nics: {
                    address?: string;
                    bridge: string;
                    device_index: number;
                    filter_digest?: string;
                    mac: string;
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                    model: string;
                    nic_id: string;
                    rate: {
                        egress: {
                            /** Format: uint64-decimal */
                            average_bps?: `${bigint}`;
                            /** Format: uint64-decimal */
                            burst_bytes?: `${bigint}`;
                            /** Format: uint64-decimal */
                            peak_bps?: `${bigint}`;
                        };
                        ingress: {
                            /** Format: uint64-decimal */
                            average_bps?: `${bigint}`;
                            /** Format: uint64-decimal */
                            burst_bytes?: `${bigint}`;
                            /** Format: uint64-decimal */
                            peak_bps?: `${bigint}`;
                        };
                        queues?: number;
                    };
                    target: string;
                    virtfusion_policy_digest?: string;
                    vlan_id?: number;
                }[];
                on_boot: boolean;
                os_init: {
                    data_source: string;
                    kind: string;
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                };
                resources: {
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                    /** Format: uint64-decimal */
                    memory_bytes: `${bigint}`;
                    /** Format: uint64-decimal */
                    memory_maximum_bytes: `${bigint}`;
                    vcpus: number;
                    vcpus_maximum: number;
                };
                schema_version: number;
                security: {
                    isolation: string;
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                    nic_policy: string;
                };
                tags?: string[];
                unknown?: {
                    artifact_set_digest: string;
                    management: {
                        /** @enum {string} */
                        level: "canonical" | "compatible" | "preserved_only";
                        reason?: string;
                    };
                };
            };
        };
        /** @enum {string} */
        "domain.ServerCreatedAtSource": "administrator_confirmed" | "platform" | "trusted_import";
        "domain.ServerCredential": {
            /** Format: date-time */
            applied_at: string;
            binding_generation: number;
            /** Format: date-time */
            created_at: string;
            purpose: components["schemas"]["domain.OperationSecretPurpose"];
            server_id: string;
            source_operation_id: string;
            username: string;
        };
        "domain.ServerDelegation": {
            actions: components["schemas"]["domain.Action"][];
            end_reason?: string;
            generation: number;
            grantee_membership_id: string;
            grantor_user_id: string;
            group_id: string;
            id: string;
            interval: components["schemas"]["domain.EffectiveInterval"];
            membership_generation: number;
            owner_assignment_id: string;
            server_id: string;
        };
        "domain.ServerEntitlement": {
            actor_id: string;
            /** Format: date-time */
            cycle_anchor_utc: string;
            id: string;
            interval: components["schemas"]["domain.EffectiveInterval"];
            plan_revision_id: string;
            reason?: string;
            server_id: string;
        };
        /** @enum {string} */
        "domain.ServerKind": "native_qemu" | "pve_lxc" | "pve_qemu";
        /** @enum {string} */
        "domain.ServerLifecycle": "active" | "deleted" | "destroying" | "error" | "provisioning";
        "domain.ServerNetworkOption": {
            id: string;
            kind: components["schemas"]["domain.NetworkKind"];
            name: string;
            prefixes: components["schemas"]["domain.ServerNetworkPrefixOption"][];
            vlan_id?: number;
        };
        "domain.ServerNetworkPrefixOption": {
            address_assignment_mode: components["schemas"]["domain.AddressAssignmentMode"];
            allocation_mode: components["schemas"]["domain.IPAllocationMode"];
            delegated_prefix_length?: number;
            id: string;
            prefix: string;
        };
        "domain.ServerStorageOption": {
            name: string;
            storage: components["schemas"]["domain.StorageRef"];
        };
        "domain.SignedBytes": {
            magnitude: components["schemas"]["domain.Bytes"];
            negative: boolean;
        };
        "domain.SSHAddress": {
            host: string;
            port: number;
        };
        "domain.StorageLocation": {
            active: boolean;
            available_bytes: components["schemas"]["domain.Bytes"];
            capacity_bytes: components["schemas"]["domain.Bytes"];
            /** Format: date-time */
            created_at: string;
            device: string;
            filesystem: string;
            host_id: number;
            id: string;
            lifecycle: components["schemas"]["domain.ResourceLifecycle"];
            mount_identity: string;
            name: string;
            /** Format: date-time */
            observed_at: string;
            provider_id: string;
            qualification: components["schemas"]["domain.StorageQualification"];
            root_path: string;
            /** Format: date-time */
            updated_at: string;
            used_bytes: components["schemas"]["domain.Bytes"];
        };
        "domain.StoragePool": {
            backend_identity: string;
            capabilities: string[];
            capacity_bytes: components["schemas"]["domain.Bytes"];
            /** Format: date-time */
            created_at: string;
            host_id?: number;
            id: string;
            lifecycle: components["schemas"]["domain.ResourceLifecycle"];
            name: string;
            provider_id: string;
            shared: boolean;
            /** Format: date-time */
            updated_at: string;
        };
        "domain.StorageQualification": {
            direct_io: boolean;
            discard: boolean;
            flush: boolean;
            fua: boolean;
            io_engines: string[];
            persistent_bitmap: boolean;
            /** Format: date-time */
            qualified_at: string;
            reflink: boolean;
            sparse: boolean;
        };
        "domain.StorageRef": {
            storage_location_id?: string;
            storage_pool_id?: string;
        };
        "domain.SystemSetting": {
            key: string;
            revision: number;
            /** Format: date-time */
            updated_at: string;
            updated_by: string;
            value: unknown;
        };
        /** @enum {string} */
        "domain.TrafficDirection": "both" | "egress" | "ingress";
        /** @enum {string} */
        "domain.TrafficEnforcement": "disconnect" | "none" | "rate_limit";
        "domain.TrafficPolicy": {
            direction: components["schemas"]["domain.TrafficDirection"];
            enforcement: components["schemas"]["domain.TrafficEnforcement"];
            enforcement_rate_kbps: number;
            warning_thresholds_basis_points: number[];
        };
        "domain.UnlockServerIntent": {
            binding_generation: number;
            expected_lock: string;
            expected_revision: string;
            reason: string;
        };
        "domain.UsageAdjustment": {
            actor: components["schemas"]["domain.PrincipalRef"];
            /** Format: date-time */
            created_at: string;
            cycle_id: string;
            egress_bytes_delta: components["schemas"]["domain.SignedBytes"];
            id: string;
            ingress_bytes_delta: components["schemas"]["domain.SignedBytes"];
            reason: string;
            referenced_record?: components["schemas"]["domain.UsageRecordRef"];
        };
        /** @enum {string} */
        "domain.UsageCompleteness": "complete" | "incomplete";
        "domain.UsageCycle": {
            counted_bytes: components["schemas"]["domain.Bytes"];
            cycle_months: number;
            direction: components["schemas"]["domain.TrafficDirection"];
            egress_bytes: components["schemas"]["domain.Bytes"];
            /** Format: date-time */
            ends_at: string;
            enforcement: components["schemas"]["domain.TrafficEnforcement"];
            enforcement_rate_kbps: number;
            entitlement_id: string;
            /** Format: date-time */
            finalized_at?: string;
            id: string;
            included_bytes: components["schemas"]["domain.Bytes"];
            ingress_bytes: components["schemas"]["domain.Bytes"];
            overage_bytes: components["schemas"]["domain.Bytes"];
            owner_id: string;
            owner_name: string;
            plan_name: string;
            plan_revision_id: string;
            plan_revision_number: number;
            quota_active_sources: number;
            /** Format: date-time */
            quota_applied_at?: string;
            quota_binding_generation: number;
            quota_counted_bytes: components["schemas"]["domain.Bytes"];
            quota_enforced: boolean;
            quota_error_code?: string;
            /** Format: date-time */
            quota_observed_at?: string;
            quota_reached_thresholds: number[];
            /** Format: date-time */
            scheduled_end_at: string;
            server_id: string;
            server_name: string;
            /** Format: date-time */
            started_at: string;
            state: components["schemas"]["domain.UsageCycleState"];
            traffic_policy_host_name: string;
            traffic_policy_revision: number;
            warning_thresholds_basis_points: number[];
        };
        "domain.UsageCycleEvidence": {
            boundaries: components["schemas"]["domain.UsageRecordEvidence"][];
            cycle_id: string;
            /** Format: date-time */
            from: string;
            intervals: components["schemas"]["domain.UsageIntervalEvidence"][];
            raw: components["schemas"]["domain.UsageRecordEvidence"][];
            resolution: string;
            rollups: components["schemas"]["domain.UsageRollupEvidence"][];
            /** Format: date-time */
            through: string;
        };
        /** @enum {string} */
        "domain.UsageCycleState": "closing" | "finalized" | "open" | "ready";
        "domain.UsageGap": {
            /** Format: date-time */
            detected_at: string;
            first_missing_sequence: number;
            host_id: number;
            id: string;
            installation_id: string;
            last_missing_sequence: number;
            /** Format: date-time */
            observed_after?: string;
            /** Format: date-time */
            observed_before?: string;
            reason: string;
            resolution?: string;
            /** Format: date-time */
            resolved_at?: string;
        };
        "domain.UsageIntervalEvidence": {
            completeness: components["schemas"]["domain.UsageCompleteness"];
            egress_bytes: components["schemas"]["domain.Bytes"];
            /** Format: date-time */
            ended_at: string;
            first_sequence: number;
            host_name: string;
            ingress_bytes: components["schemas"]["domain.Bytes"];
            last_sequence: number;
            nic_index: number;
            /** Format: date-time */
            started_at: string;
        };
        "domain.UsageLineItem": {
            adjustment_id?: string;
            /** Format: date-time */
            created_at: string;
            cycle_id: string;
            id: string;
            kind: string;
            quantity: components["schemas"]["domain.SignedBytes"];
        };
        "domain.UsageRecordEvidence": {
            boundary?: components["schemas"]["domain.CounterBoundary"];
            /** Format: date-time */
            boundary_at?: string;
            checksum: string;
            counter_epoch: number;
            egress_bytes: components["schemas"]["domain.Bytes"];
            host_id: number;
            host_name: string;
            ingress_bytes: components["schemas"]["domain.Bytes"];
            installation_id: string;
            monotonic_nanos: number;
            nic_index: number;
            /** Format: date-time */
            observed_at: string;
            record_version: number;
            sequence: number;
            source_id: string;
        };
        "domain.UsageRecordRef": {
            host_id: number;
            installation_id: string;
            sequence: number;
        };
        "domain.UsageRollupEvidence": {
            /** Format: date-time */
            bucket_at: string;
            checksum: string;
            completeness: components["schemas"]["domain.UsageCompleteness"];
            egress_bytes: components["schemas"]["domain.Bytes"];
            first_sequence: number;
            host_id: number;
            host_name: string;
            ingress_bytes: components["schemas"]["domain.Bytes"];
            last_sequence: number;
            nic_id: string;
            nic_index: number;
            resolution: string;
            source_id: string;
        };
        "domain.User": {
            /** Format: date-time */
            closed_at?: string;
            /** Format: date-time */
            created_at: string;
            email: string;
            first_name: string;
            id: string;
            last_name: string;
            lifecycle: components["schemas"]["domain.UserLifecycle"];
            number: number;
            role: components["schemas"]["domain.Role"];
            /** Format: date-time */
            updated_at: string;
        };
        /** @enum {string} */
        "domain.UserLifecycle": "active" | "closed" | "suspended";
        "domain.UserSSHKey": {
            /** Format: date-time */
            created_at: string;
            fingerprint: string;
            id: string;
            name: string;
            public_key: string;
            /** Format: date-time */
            revoked_at?: string;
            user_id: string;
        };
        "domain.VirtualizationDefaults": {
            lxc: components["schemas"]["domain.LXCVirtualizationDefaults"];
            qemu: components["schemas"]["domain.QEMUDefaults"];
            schema_version: number;
        };
        "domain.VolumeBacking": {
            format: string;
            location_id: string;
            object_path: string;
            virtual_bytes: components["schemas"]["domain.Bytes"];
        };
        /** @enum {string} */
        "domain.VolumeBackingState": "mapped" | "none" | "protected";
        "domain.VolumeBitmap": {
            flags?: string[];
            granularity: number;
            name: string;
        };
        /** @enum {string} */
        "domain.VolumeDeleteMode": "discard" | "logical";
        "domain.WebhookEndpoint": {
            /** Format: date-time */
            created_at: string;
            enabled: boolean;
            event_kinds: string[];
            id: string;
            name: string;
            /** Format: date-time */
            updated_at: string;
            url: string;
        };
        "domain.ZFSARC": {
            max_bytes: components["schemas"]["domain.Bytes"];
            size_bytes: components["schemas"]["domain.Bytes"];
        };
        "enrollment.PairingOptions": {
            allow_experimental_arm64?: boolean;
            architecture?: string;
        };
        "enrollment.PairingWindow": {
            architecture: string;
            code?: string;
            /** Format: date-time */
            expires_at: string;
            host_id: number;
            purpose: string;
            release_digest: string;
        };
        "firewall_policies.createFirewallPolicyView": {
            firewall_policy: components["schemas"]["control.FirewallPolicyCreated"];
            reused: boolean;
        };
        "groups.createGroupView": {
            group: components["schemas"]["domain.Group"];
            membership: components["schemas"]["domain.GroupMembership"];
            reused: boolean;
        };
        "health.liveView": {
            ok: boolean;
        };
        "health.readyView": {
            ready: boolean;
        };
        "hosts.createHostView": {
            host: components["schemas"]["httpresource.HostSummary"];
            reused: boolean;
        };
        "hosts.getHostSettingsView": {
            settings: components["schemas"]["domain.SystemSetting"][];
        };
        /** @enum {string} */
        "httpboundary.HTTPErrorCode": "unauthorized" | "incorrect_current_password" | "mfa_choice_required" | "forbidden" | "invalid_request" | "recent_authentication_required" | "validation_failed" | "not_found" | "conflict" | "host_interface_in_use" | "pve_migration_network" | "pve_migration_nic_unsupported" | "native_migration_ip_change" | "pve_migration_ip_change" | "pve_migration_ip_change_offline" | "pve_migration_ip_change_unsupported" | "virtfusion_version_unknown" | "virtfusion_version_too_old" | "virtfusion_version_unsupported" | "virtfusion_native_filters" | "virtfusion_rules_unavailable" | "tenant_firewall_requires_native" | "serial_console_busy" | "serial_console_unavailable" | "capacity_exceeded" | "capability_missing" | "node_reenrollment_required" | "node_start_failed" | "node_state_incompatible" | "node_release_incompatible" | "host_offline_confirmation_required" | "node_initialization_failed" | "ssh_authentication_failed" | "ssh_endpoint_unreachable" | "ssh_protocol_invalid" | "config_changed" | "provider_unavailable" | "host_unreachable" | "operation_uncertain" | "secret_expired" | "maintenance_mode" | "not_ready" | "update_running" | "already_current" | "update_unavailable" | "rate_limited" | "internal_error";
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.APIToken_": {
            items: components["schemas"]["domain.APIToken"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.AuditEvent_": {
            items: components["schemas"]["domain.AuditEvent"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.AvailabilityZone_": {
            items: components["schemas"]["domain.AvailabilityZone"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.BackendInventory_": {
            items: components["schemas"]["domain.BackendInventory"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.BackupPlan_": {
            items: components["schemas"]["domain.BackupPlan"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.BackupPlanRevision_": {
            items: components["schemas"]["domain.BackupPlanRevision"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.BackupRepositoryRevision_": {
            items: components["schemas"]["domain.BackupRepositoryRevision"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.BackupRepositoryView_": {
            items: components["schemas"]["domain.BackupRepositoryView"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.CatalogImage_": {
            items: components["schemas"]["domain.CatalogImage"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.FirewallPolicyRevision_": {
            items: components["schemas"]["domain.FirewallPolicyRevision"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.FirewallPolicyView_": {
            items: components["schemas"]["domain.FirewallPolicyView"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.Group_": {
            items: components["schemas"]["domain.Group"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.GroupDelegation_": {
            items: components["schemas"]["domain.GroupDelegation"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.GroupInvitation_": {
            items: components["schemas"]["domain.GroupInvitation"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.GroupMember_": {
            items: components["schemas"]["domain.GroupMember"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.HostUsageSummary_": {
            items: components["schemas"]["domain.HostUsageSummary"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ImageRevision_": {
            items: components["schemas"]["domain.ImageRevision"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.Maintenance_": {
            items: components["schemas"]["domain.Maintenance"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.MaintenanceDelivery_": {
            items: components["schemas"]["domain.MaintenanceDelivery"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.MaintenanceRevision_": {
            items: components["schemas"]["domain.MaintenanceRevision"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ObjectEndpointRevision_": {
            items: components["schemas"]["domain.ObjectEndpointRevision"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ObjectEndpointView_": {
            items: components["schemas"]["domain.ObjectEndpointView"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.Plan_": {
            items: components["schemas"]["domain.Plan"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.PlanRevision_": {
            items: components["schemas"]["domain.PlanRevision"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ProvisioningProfile_": {
            items: components["schemas"]["domain.ProvisioningProfile"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ProvisioningProfileRevision_": {
            items: components["schemas"]["domain.ProvisioningProfileRevision"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.QueueEvent_": {
            items: components["schemas"]["domain.QueueEvent"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.RescueImageOption_": {
            items: components["schemas"]["domain.RescueImageOption"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ReverseDNSRecord_": {
            items: components["schemas"]["domain.ReverseDNSRecord"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ServerNetworkOption_": {
            items: components["schemas"]["domain.ServerNetworkOption"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ServerStorageOption_": {
            items: components["schemas"]["domain.ServerStorageOption"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.StorageLocation_": {
            items: components["schemas"]["domain.StorageLocation"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.StoragePool_": {
            items: components["schemas"]["domain.StoragePool"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.User_": {
            items: components["schemas"]["domain.User"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_network_interfaces.serverNICAddress_": {
            items: components["schemas"]["network_interfaces.serverNICAddress"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.backupRepositorySummary_": {
            items: components["schemas"]["id.backupRepositorySummary"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_httpresource.HostSummary_": {
            items: components["schemas"]["httpresource.HostSummary"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_store.EmergencyNetworkBlockView_": {
            items: components["schemas"]["store.EmergencyNetworkBlockView"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_store.IPGroupSummary_": {
            items: components["schemas"]["store.IPGroupSummary"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_store.NetworkSummary_": {
            items: components["schemas"]["store.NetworkSummary"][];
            next_cursor?: string;
        };
        "httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_store.RetainedBackup_": {
            items: components["schemas"]["store.RetainedBackup"][];
            next_cursor?: string;
        };
        HTTPErrorEnvelope: {
            error: {
                code: components["schemas"]["httpboundary.HTTPErrorCode"];
                message: string;
                request_id: string;
            };
        };
        "httpresource.HostSummary": {
            architecture?: string;
            availability_zone_id: string;
            availability_zone_name: string;
            capabilities: components["schemas"]["domain.CapabilitySet"];
            connected: boolean;
            enabled: boolean;
            id: number;
            /** Format: date-time */
            last_heartbeat_at?: string;
            lifecycle: components["schemas"]["domain.HostLifecycle"];
            maintenance: boolean;
            migration_transfer_ready: boolean;
            name: string;
            profile: components["schemas"]["domain.NodeProfile"];
            provider_id: string;
            provider_profile: components["schemas"]["domain.ProviderProfile"];
            pve_cluster_identity?: string;
            pve_node_name?: string;
            ssh_address: string;
            ssh_port: number;
            version?: string;
        };
        "httpresource.MailPreferenceChangeView": {
            preference: components["schemas"]["domain.MailPreference"];
            reused: boolean;
        };
        "httpresource.OperationSubmission": {
            operation: components["schemas"]["httpresource.OperationView"];
            reused: boolean;
        };
        "httpresource.OperationView": {
            actor: {
                id: string;
                /** @enum {string} */
                kind: "api_token" | "system" | "user";
                /** @enum {string} */
                role: "administrator" | "operator" | "support" | "user" | "viewer" | "";
            };
            attention?: string;
            binding_generation?: number;
            cancellation_allowed: boolean;
            /** Format: date-time */
            created_at: string;
            dispatch_count: number;
            error_code?: string;
            error_message?: string;
            /** Format: date-time */
            finished_at?: string;
            id: string;
            input: unknown;
            input_digest: string;
            phase: string;
            provider_task_ref?: string;
            resources: {
                id: string;
                /** @enum {string} */
                kind: "authentication" | "availability_zone" | "backend" | "backup" | "backup_plan" | "backup_plan_revision" | "backup_repository" | "catalog_image" | "group" | "group_membership" | "host" | "host_network" | "image_revision" | "image_subscription" | "live_migration_session" | "maintenance" | "media_assignment" | "migration_retention" | "nic_policy" | "network" | "network_interface" | "object_endpoint" | "plan" | "plan_revision" | "provisioning_profile" | "profile_revision" | "provider" | "release" | "rescue_session" | "reverse_dns_provider" | "reverse_dns_record" | "server" | "server_delegation" | "storage_location" | "storage_pool" | "system_setting" | "usage_cycle" | "usage_ledger" | "user" | "volume";
            }[];
            retry_allowed: boolean;
            retry_of?: string;
            /** Format: date-time */
            started_at?: string;
            /** @enum {string} */
            state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
            /** @enum {string} */
            type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
        } | {
            attention?: string;
            /** Format: date-time */
            created_at: string;
            error_code?: string;
            /** Format: date-time */
            finished_at?: string;
            id: string;
            phase: string;
            retry_of?: string;
            /** @enum {string} */
            secret_purpose?: "backup_repository_key" | "cloud_init" | "console" | "image_source" | "initial_credential" | "password_reset" | "rescue_credential";
            server_id?: string;
            /** Format: date-time */
            started_at?: string;
            /** @enum {string} */
            state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
            /** @enum {string} */
            type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
        };
        "httpresource.ServerProductOperation": {
            attention?: string;
            /** Format: date-time */
            created_at: string;
            error_code?: string;
            /** Format: date-time */
            finished_at?: string;
            id: string;
            phase: string;
            retry_of?: string;
            secret_purpose?: components["schemas"]["domain.OperationSecretPurpose"];
            server_id?: string;
            /** Format: date-time */
            started_at?: string;
            state: components["schemas"]["domain.OperationState"];
            type: components["schemas"]["domain.OperationType"];
        };
        "id.addNetworkDelegationView": {
            operations: components["schemas"]["domain.Operation"][];
            prefix: components["schemas"]["domain.NetworkPrefix"];
            reused: boolean;
        };
        "id.addNetworkIPRangeView": {
            range: components["schemas"]["domain.NetworkIPRange"];
            reused: boolean;
        };
        "id.addNetworkPrefixView": {
            operations: components["schemas"]["domain.Operation"][];
            prefix: components["schemas"]["domain.NetworkPrefix"];
            reused: boolean;
        };
        "id.assignFirewallPolicyView": {
            assignment: components["schemas"]["store.FirewallPolicyAssignResult"];
            reused: boolean;
        };
        "id.assignServerBackupPlanView": {
            assignment: components["schemas"]["domain.ServerBackupPlanAssignment"];
            reused: boolean;
        };
        "id.backupRepositorySummary": {
            id: string;
            lifecycle: components["schemas"]["domain.ResourceLifecycle"];
            name: string;
        };
        "id.bindNetworkHostInput": {
            target: components["schemas"]["domain.NetworkHostTarget"];
        };
        "id.changeAvailabilityZoneView": {
            host: components["schemas"]["httpresource.HostSummary"];
            reused: boolean;
        };
        "id.changeCatalogImageEnabledInput": {
            enabled: boolean;
        };
        "id.changeCatalogImageEnabledView": {
            image: components["schemas"]["domain.CatalogImage"];
            reused: boolean;
        };
        "id.changeGroupMembershipRoleView": {
            membership: components["schemas"]["domain.GroupMembership"];
            reused: boolean;
        };
        "id.changeHostEnabledInput": {
            enabled: boolean;
        };
        "id.changeHostEnabledView": {
            host: components["schemas"]["httpresource.HostSummary"];
            reused: boolean;
        };
        "id.changeHostEndpointView": {
            host: components["schemas"]["httpresource.HostSummary"];
        };
        "id.changeIPGroupAddressAssignmentModeView": {
            ip_group: components["schemas"]["domain.NetworkPrefix"];
            reused: boolean;
        };
        "id.changeIPGroupAvailabilityZoneView": {
            ip_group: components["schemas"]["domain.NetworkPrefix"];
            reused: boolean;
        };
        "id.changeNativeConfigTrackingView": {
            reused: boolean;
            state: components["schemas"]["domain.NativeConfigState"];
        };
        "id.changeNoticeView": {
            notice: components["schemas"]["domain.Maintenance"];
            reused: boolean;
        };
        "id.changePlanView": {
            /** Format: date-time */
            effective_at: string;
            entitlement?: components["schemas"]["domain.ServerEntitlement"];
            plan_revision_id: string;
            retains_qos?: boolean;
            reused: boolean;
        };
        "id.changeServerConfigurationView": {
            operation: components["schemas"]["domain.Operation"];
            reused: boolean;
        };
        "id.changeServerDelegationView": {
            delegation: components["schemas"]["domain.ServerDelegation"];
            reused: boolean;
        };
        "id.changeServerStateView": {
            reused: boolean;
            server: components["schemas"]["domain.Server"];
        };
        "id.changeUserLifecycleView": {
            reused: boolean;
            user: components["schemas"]["domain.User"];
        };
        "id.changeUserProfileView": {
            reused: boolean;
            user: components["schemas"]["domain.User"];
        };
        "id.changeUserRoleView": {
            reused: boolean;
            user: components["schemas"]["domain.User"];
        };
        /** @enum {string} */
        "id.claimCredentialPurpose": "initial_credential" | "rescue_credential";
        "id.claimOperationSecretInput": {
            purpose: components["schemas"]["id.claimCredentialPurpose"];
        };
        "id.claimOperationSecretView": {
            purpose: components["schemas"]["id.claimCredentialPurpose"];
            secret: string;
        };
        "id.closeGroupView": {
            group: components["schemas"]["domain.Group"];
            reused: boolean;
        };
        "id.configurationPlanInput": {
            desired: components["schemas"]["domain.ServerConfigurationValue"];
        };
        "id.confirmHostKeyView": {
            host: components["schemas"]["httpresource.HostSummary"];
        };
        "id.consoleTicketResponse": {
            /** Format: date-time */
            expires_at: string;
            password: string;
            url: string;
        };
        "id.createCatalogImageCopiesView": {
            items: components["schemas"]["id.imageCopyMutationResult"][];
        };
        "id.createGroupInvitationView": {
            invitation: components["schemas"]["domain.GroupInvitation"];
            reused: boolean;
        };
        "id.deleteCatalogImageView": {
            image: components["schemas"]["domain.CatalogImage"];
            reused: boolean;
        };
        "id.ejectServerMediaInput": Record<string, never>;
        "id.enrollHostView": {
            host: components["schemas"]["httpresource.HostSummary"];
        };
        "id.executeNativeNormalizationView": {
            operation: components["schemas"]["domain.Operation"];
            reused: boolean;
        };
        "id.finishServerMigrationView": {
            operation: components["schemas"]["httpresource.OperationView"];
            reused: boolean;
        };
        "id.getFirewallPolicyAssignmentView": {
            assignment: components["schemas"]["domain.FirewallPolicyAssignment"] | null;
        };
        "id.getHostRemovalBlockersView": {
            blockers: components["schemas"]["store.HostRemovalBlocker"][];
        };
        "id.getNodePairingView": {
            pairing: components["schemas"]["enrollment.PairingWindow"] | null;
        };
        "id.getNoticeView": {
            delivery_pending: boolean;
            notice: components["schemas"]["domain.Maintenance"];
        };
        "id.getServerBackupPlanView": {
            assignment: components["schemas"]["domain.ServerBackupPlanAssignment"] | null;
            plan?: components["schemas"]["domain.BackupPlan"];
            revision?: components["schemas"]["domain.BackupPlanRevision"];
        };
        "id.groupDetail": {
            group: components["schemas"]["domain.Group"];
            membership?: components["schemas"]["domain.GroupMembership"];
        };
        "id.hostBatchActionRequest": {
            host_ids: number[];
        };
        "id.hostBatchActionResult": {
            error_code?: string;
            host?: components["schemas"]["httpresource.HostSummary"];
            host_id: number;
            reused?: boolean;
        };
        "id.hostCapacityPolicyRequest": {
            expected_revision: number;
            limits: components["schemas"]["domain.HostCapacityLimits"];
        };
        "id.hostEndpointChange": {
            ssh_address: string;
            ssh_port: number;
        };
        "id.hostEnrollmentChange": {
            provider_profile: components["schemas"]["domain.ProviderProfile"];
            ssh_address: string;
            ssh_port: number;
        };
        "id.hostEnrollmentCredential": {
            allow_experimental_arm64?: boolean;
            password?: string;
            private_key?: string;
        };
        "id.hostKeyConfirmation": {
            fingerprint: string;
        };
        "id.hostKSMPolicyRequest": {
            expected_revision: number;
            override?: boolean;
        };
        "id.hostMaintenanceRequest": {
            maintenance: boolean;
        };
        "id.hostNetworkInterfacesView": {
            items: components["schemas"]["store.HostNetworkInterface"][];
        };
        "id.hostNetworkMappingsView": {
            items: components["schemas"]["store.HostNetworkMapping"][];
        };
        "id.hostRefreshRequest": {
            meter_audit?: boolean;
            network: boolean;
        };
        "id.hostTrafficPolicyRequest": {
            expected_revision: number;
            overrides: components["schemas"]["domain.HostTrafficPolicyOverrides"];
        };
        "id.hostVirtualizationDefaultsRequest": {
            expected_revision: number;
            overrides: components["schemas"]["domain.HostVirtualizationOverrides"];
        };
        "id.imageCopiesCreateRequest": {
            targets: components["schemas"]["domain.StorageRef"][];
        };
        "id.imageCopyMutationResult": {
            error_code?: string;
            operation?: components["schemas"]["domain.Operation"];
            reused: boolean;
            storage: components["schemas"]["domain.StorageRef"];
        };
        "id.importCatalogImageView": {
            reused: boolean;
            revision: components["schemas"]["domain.ImageRevision"];
        };
        "id.installImagesResponse": {
            default_timezone: string;
            items: components["schemas"]["store.InstallImageOption"][];
        };
        "id.installResponse": {
            operation: components["schemas"]["httpresource.ServerProductOperation"];
            reused: boolean;
        };
        "id.listCatalogImageCopyTargetsView": {
            items: components["schemas"]["domain.ImageCopyTarget"][];
        };
        "id.listHostResourceOptionsView": {
            networks: components["schemas"]["store.HostNetworkOption"][];
            storages: components["schemas"]["store.HostStorageOption"][];
        };
        "id.listServerSSHKeyOptionsView": {
            items: components["schemas"]["domain.UserSSHKey"][];
        };
        "id.mediaMountInput": {
            image_revision_id: string;
            slot: number;
        };
        "id.migrationResolutionInput": {
            decision: components["schemas"]["domain.NativeMigrationResolveDecision"];
        };
        "id.nativeConfigRolloutInput": {
            pending_revision_id: string;
            plan_digest: string;
        };
        "id.nativeNormalizationExecutionInput": {
            plan_digest: string;
        };
        "id.networkHostBindingView": {
            binding: components["schemas"]["domain.NetworkHostBinding"];
            reused: boolean;
        };
        "id.noticeAudienceView": {
            server_count: number;
            servers: components["schemas"]["domain.MaintenanceServer"][];
            user_count: number;
        };
        "id.passwordResetInput": {
            generate: boolean;
            password: string;
            username: string;
        };
        "id.probeHostKeyView": {
            fingerprint: string;
            host: components["schemas"]["httpresource.HostSummary"];
        };
        "id.publishBackupPlanView": {
            reused: boolean;
            revision: components["schemas"]["domain.BackupPlanRevision"];
        };
        "id.publishBackupRepositoryRevisionView": {
            reused: boolean;
            revision: components["schemas"]["domain.BackupRepositoryRevision"];
        };
        "id.publishFirewallPolicyRevisionView": {
            reused: boolean;
            revision: components["schemas"]["domain.FirewallPolicyRevision"];
        };
        "id.publishHostDefaultView": {
            publication: components["schemas"]["domain.HostDefaultPublication"];
            reused: boolean;
        };
        "id.publishObjectEndpointRevisionView": {
            reused: boolean;
            revision: components["schemas"]["domain.ObjectEndpointRevision"];
        };
        "id.publishPlanView": {
            reused: boolean;
            revision: components["schemas"]["domain.PlanRevision"];
        };
        "id.publishProfileView": {
            reused: boolean;
            revision: components["schemas"]["domain.ProvisioningProfileRevision"];
        };
        "id.pveImportRequest": {
            candidate_id: string;
            /** Format: date-time */
            created_at: string;
            disk_mappings: components["schemas"]["domain.NativeImportDiskMapping"][];
            expected_digest: string;
            name: string;
            network_mappings: components["schemas"]["domain.PVEImportNetworkMapping"][];
            owner_id: string;
            plan_revision_id: string;
            storage_mappings: components["schemas"]["domain.PVEImportStorageMapping"][];
        };
        "id.rebindServerView": {
            operation: components["schemas"]["httpresource.OperationView"];
            reused: boolean;
        };
        "id.releaseNetworkIPReservationView": {
            reservation: components["schemas"]["domain.IPReservation"];
            reused: boolean;
        };
        "id.removeGroupMembershipView": {
            membership: components["schemas"]["domain.GroupMembership"];
            reused: boolean;
        };
        "id.removeHostRequest": {
            confirm_offline?: boolean;
        };
        "id.renameAvailabilityZoneView": {
            availability_zone: components["schemas"]["domain.AvailabilityZone"];
            reused: boolean;
        };
        "id.renameGroupView": {
            group: components["schemas"]["domain.Group"];
            reused: boolean;
        };
        "id.renameHostView": {
            host: components["schemas"]["httpresource.HostSummary"];
            reused: boolean;
        };
        "id.repairHostControlIdentityView": {
            host: components["schemas"]["httpresource.HostSummary"];
        };
        "id.replaceUserRecoveryCodesView": {
            mfa: components["schemas"]["store.MFAStatus"];
            recovery_codes: string[];
            reused: boolean;
        };
        "id.reserveNetworkIPRangeView": {
            reservation: components["schemas"]["domain.IPReservation"];
            reused: boolean;
        };
        "id.resetServerPasswordView": {
            operation: components["schemas"]["httpresource.OperationView"];
            password?: string;
            reused: boolean;
        };
        "id.resetUserPasswordView": {
            reused: boolean;
            user: components["schemas"]["domain.User"];
        };
        "id.resolveDeletionInput": {
            evidence_digest: string;
            reason: string;
        };
        "id.resolveMeterAuditView": {
            event: components["schemas"]["domain.MeterIntegrityEvent"];
            reused: boolean;
        };
        "id.respondGroupInvitationView": {
            invitation: components["schemas"]["domain.GroupInvitation"];
            membership: components["schemas"]["domain.GroupMembership"] | null;
            reused: boolean;
        };
        "id.restoreGroupOwnerView": {
            group: components["schemas"]["domain.Group"];
            membership: components["schemas"]["domain.GroupMembership"];
            reused: boolean;
        };
        "id.retainVolumeInput": {
            evidence_digest: string;
            reason: string;
        };
        "id.retireBackupPlanRevisionView": {
            retirement: components["schemas"]["control.RevisionRetired"];
            reused: boolean;
        };
        "id.retirePlanRevisionView": {
            retirement: components["schemas"]["control.RevisionRetired"];
            reused: boolean;
        };
        "id.retireProfileRevisionView": {
            retirement: components["schemas"]["control.RevisionRetired"];
            reused: boolean;
        };
        "id.revealServerCredentialView": {
            credential: components["schemas"]["domain.ServerCredential"];
            password: string;
        };
        "id.revokeGroupInvitationView": {
            invitation: components["schemas"]["domain.GroupInvitation"];
            reused: boolean;
        };
        "id.revokeServerDelegationView": {
            delegation: components["schemas"]["domain.ServerDelegation"];
            reused: boolean;
        };
        "id.rolloutFirewallPolicyRevisionView": {
            reused: boolean;
            rollout: components["schemas"]["store.FirewallPolicyRolloutResult"];
        };
        "id.rolloutNativeConfigView": {
            operation: components["schemas"]["domain.Operation"];
            reused: boolean;
        };
        "id.serverBatchActionItem": {
            format_all_disks?: boolean;
            idempotency_key?: string;
            image_id?: string;
            password?: string;
            server_id: string;
            timezone?: string;
        };
        "id.serverBatchActionRequest": {
            items: components["schemas"]["id.serverBatchActionItem"][];
        };
        "id.serverRebindInput": {
            expected_generation: number;
            inventory_id: string;
        };
        "id.startNodePairingView": {
            pairing: components["schemas"]["enrollment.PairingWindow"];
        };
        "id.submitHostBatchActionView": {
            items: components["schemas"]["id.hostBatchActionResult"][];
        };
        "id.transferServerOwnerView": {
            assignment: components["schemas"]["domain.ServerAssignment"];
            reused: boolean;
        };
        "id.unlockPVEGuestView": {
            operation: components["schemas"]["httpresource.OperationView"];
            reused: boolean;
        };
        "id.updateBackupPlanDraftView": {
            draft: components["schemas"]["domain.BackupPlanDraft"];
            reused: boolean;
        };
        "id.updatePlanDraftView": {
            draft: components["schemas"]["domain.PlanDraft"];
            reused: boolean;
        };
        "id.updateProfileDraftView": {
            draft: components["schemas"]["domain.ProvisioningProfileDraft"];
            reused: boolean;
        };
        "image_copy_batches.deleteCatalogImageCopyBatchView": {
            items: components["schemas"]["image_copy_batches.imageCopyDeleteResult"][];
        };
        "image_copy_batches.imageCopiesDeleteRequest": {
            copy_ids: string[];
        };
        "image_copy_batches.imageCopyDeleteResult": {
            copy_id: string;
            error_code?: string;
            operation?: components["schemas"]["domain.Operation"];
        };
        "image_subscriptions.enabledInput": {
            enabled: boolean;
        };
        "image_subscriptions.subscriptionsView": {
            items: components["schemas"]["store.ImageSubscription"][];
        };
        "imagecatalog.ImportRequest": {
            base_url: string;
            catalog_public_key_pem: string;
            name: string;
        };
        "network_interfaces.deleteServerNICIPv4BlockInput": {
            prefix?: string;
        };
        "network_interfaces.nicCreateInput": {
            firewall: boolean;
            ipv4_prefix_id?: string;
            ipv6_delegation_prefix_id?: string;
            ipv6_prefix_id?: string;
            network_id: string;
        };
        "network_interfaces.nicReaddressInput": {
            ipv4_prefix_id: string;
            ipv6_prefix_id: string;
        };
        "network_interfaces.nicUpdateInput": {
            firewall: boolean;
        };
        "network_interfaces.serverNICAddress": {
            address: string;
            id: string;
            ipv4_block_allocation_id?: string;
            lifecycle: components["schemas"]["domain.AllocationLifecycle"];
            reverse_dns_available: boolean;
        };
        "network_interfaces.tenantFirewallApplyView": {
            firewall: components["schemas"]["domain.NICFirewallRules"];
            operation: components["schemas"]["httpresource.ServerProductOperation"];
        };
        "network_policies.getNetworkPolicyBaselineView": {
            revision: string;
        };
        "networks.createEmergencyNetworkBlockView": {
            result: components["schemas"]["store.EmergencyNetworkBlockResult"];
            reused: boolean;
        };
        "networks.createNetworkView": {
            network: components["schemas"]["control.NetworkCreated"];
            reused: boolean;
        };
        "node_pairing.completeNodePairingView": {
            host: components["schemas"]["httpresource.HostSummary"];
        };
        "nodepair.Completion": {
            architecture: string;
            code: string;
            fingerprint: string;
            host_id: number;
            installation_id: string;
            profile: components["schemas"]["domain.NodeProfile"];
            purpose: string;
            release_digest: string;
        };
        "nodepair.Identity": {
            certificate: string;
            /** Format: date-time */
            expires_at: string;
            fingerprint: string;
            key_fingerprint: string;
        };
        "nodepair.IdentityRequest": {
            architecture: string;
            code: string;
            csr: string;
            host_id: number;
            installation_id: string;
            profile: components["schemas"]["domain.NodeProfile"];
            purpose: string;
            release_digest: string;
        };
        "nodeproto.DeletionReview": {
            /** Format: date-time */
            captured_at: string;
            evidence_digest: string;
            object_id?: string;
            observation: components["schemas"]["nodeproto.LifecycleObservation"];
            outcome?: components["schemas"]["domain.OperationState"];
            scope: string;
            storage?: string;
        };
        "nodeproto.LifecycleObservation": {
            active: boolean;
            exists: boolean;
            lock?: string;
            pending: boolean;
            power: components["schemas"]["domain.PowerState"];
            remaining_volumes: string[];
            revision?: string;
            suspended: boolean;
            tasks: components["schemas"]["nodeproto.LifecycleTask"][];
        };
        "nodeproto.LifecycleTask": {
            active: boolean;
            reference: string;
            type: string;
        };
        "nodeproto.MeterHistoryListResponse": {
            installation_id: string;
            next_cursor: number;
            samples: components["schemas"]["nodeproto.MeterHistorySample"][];
            source_id: string;
        };
        "nodeproto.MeterHistorySample": {
            counter_epoch: number;
            egress_bytes: components["schemas"]["domain.Bytes"];
            ingress_bytes: components["schemas"]["domain.Bytes"];
            monotonic_nanos: number;
            /** Format: date-time */
            observed_at: string;
        };
        "nodeproto.NativeStorageProbeRequest": {
            root_path: string;
        };
        "nodeproto.NativeStorageProbeResponse": {
            available_bytes: components["schemas"]["domain.Bytes"];
            capacity_bytes: components["schemas"]["domain.Bytes"];
            device: string;
            filesystem: string;
            mount_identity: string;
            /** Format: date-time */
            observed_at: string;
            root_path: string;
            used_bytes: components["schemas"]["domain.Bytes"];
        };
        "nodeproto.NativeVolumeFact": {
            allocated_bytes: components["schemas"]["domain.Bytes"];
            backing_chain?: components["schemas"]["domain.VolumeBacking"][];
            backing_state: components["schemas"]["domain.VolumeBackingState"];
            bitmaps?: components["schemas"]["domain.VolumeBitmap"][];
            format: string;
            location_id: string;
            object_path: string;
            virtual_bytes: components["schemas"]["domain.Bytes"];
            volume_id: string;
        };
        "nodeproto.OperationInspection": {
            deletion?: components["schemas"]["nodeproto.DeletionReview"];
            observation: components["schemas"]["nodeproto.LifecycleObservation"];
            operation: components["schemas"]["nodeproto.OperationStatus"];
            volume?: components["schemas"]["nodeproto.VolumeRetention"];
        };
        "nodeproto.OperationStatus": {
            deletion?: components["schemas"]["nodeproto.DeletionReview"];
            error_code?: string;
            input_digest: string;
            operation_id: string;
            phase: string;
            provider_task_ref?: string;
            result?: unknown;
            retained_volume?: components["schemas"]["nodeproto.VolumeRetention"];
            state: components["schemas"]["domain.OperationState"];
            /** Format: date-time */
            updated_at: string;
        };
        "nodeproto.PVEClusterNode": {
            name: string;
            node_id?: number;
            online: boolean;
        };
        "nodeproto.VolumeRetention": {
            /** Format: date-time */
            captured_at: string;
            change: string;
            configuration_digest: string;
            delete_mode?: components["schemas"]["domain.VolumeDeleteMode"];
            device_index: number;
            evidence_digest: string;
            object: components["schemas"]["nodeproto.NativeVolumeFact"];
        };
        "notices.createNoticeView": {
            notice: components["schemas"]["domain.Maintenance"];
            reused: boolean;
        };
        "notices.previewNoticeView": {
            server_count: number;
            servers: components["schemas"]["domain.MaintenanceServer"][];
            user_count: number;
        };
        "notifications.createWebhookView": {
            reused: boolean;
            webhook: components["schemas"]["domain.WebhookEndpoint"];
        };
        "notifications.listMailTemplatesView": {
            items: components["schemas"]["domain.MailTemplate"][];
        };
        "notifications.resetMailTemplateView": {
            reused: boolean;
            template: components["schemas"]["domain.MailTemplate"];
        };
        "notifications.setMailSettingsView": {
            reused: boolean;
            settings: components["schemas"]["domain.MailSettings"];
        };
        "notifications.setMailTemplateView": {
            reused: boolean;
            template: components["schemas"]["domain.MailTemplate"];
        };
        "notifications.setWebhookStateView": {
            reused: boolean;
            webhook: components["schemas"]["domain.WebhookEndpoint"];
        };
        "object_endpoints.createObjectEndpointView": {
            object_endpoint: components["schemas"]["domain.ObjectEndpointView"];
            reused: boolean;
        };
        "options.installImagesResponse": {
            items: components["schemas"]["store.InstallImageOption"][];
        };
        "options.listBackupPlanRevisionOptionsView": {
            items: components["schemas"]["store.BackupPlanRevisionOption"][];
        };
        "options.listPlanRevisionOptionsView": {
            items: components["schemas"]["store.PlanRevisionOption"][];
        };
        "options.listProfileRevisionOptionsView": {
            items: components["schemas"]["store.ProfileRevisionOption"][];
        };
        "options.listProfileStorageOptionsView": {
            items: components["schemas"]["store.ProfileStorageOption"][];
        };
        "options.listServerOptionsView": {
            items: components["schemas"]["store.ServerOption"][];
        };
        "options.listUserOptionsView": {
            items: components["schemas"]["store.UserOption"][];
        };
        "options.listUserSSHKeyOptionsView": {
            items: components["schemas"]["domain.UserSSHKey"][];
        };
        "plans.createPlanView": {
            draft: components["schemas"]["domain.PlanDraft"];
            plan: components["schemas"]["domain.Plan"];
            reused: boolean;
        };
        "provisioning_profiles.createProfileView": {
            draft: components["schemas"]["domain.ProvisioningProfileDraft"];
            profile: components["schemas"]["domain.ProvisioningProfile"];
            reused: boolean;
        };
        "release.UpdateHost": {
            attempt_count: number;
            /** Format: date-time */
            finished_at?: string;
            host_id: number;
            /** Format: date-time */
            last_attempt_at?: string;
            last_error?: string;
            /** Format: date-time */
            next_attempt_at: string;
            old_digest: string;
            state: string;
        };
        "reverse_dns_providers.createReverseDNSProviderView": {
            provider: components["schemas"]["domain.ReverseDNSProvider"];
            reused: boolean;
        };
        "reverse_dns_providers.listReverseDNSProvidersView": {
            items: components["schemas"]["domain.ReverseDNSProvider"][];
            next_cursor?: string;
        };
        "reverse_dns.retryReverseDNSInput": Record<string, never>;
        "reverse_dns.retryReverseDNSView": {
            record: components["schemas"]["domain.ReverseDNSRecord"];
            reused: boolean;
        };
        "reverse_dns.reviewReverseDNSView": {
            record: components["schemas"]["domain.ReverseDNSRecord"];
            reused: boolean;
        };
        /** Format: binary */
        "routing.binary": string;
        "routing.Either_github.com_Ithildur_virtoka_internal_domain.ServerBackupSchedule_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverProductBackupSchedule_": {
            /** Format: date-time */
            anchor_at?: string;
            backup_plan_revision_id: string;
            blocked_reason?: string;
            delivery?: string;
            enabled: boolean;
            interval_hours: number;
            repository_id?: string;
            revision: number;
            server_id: string;
            /** @enum {string} */
            source: "customer" | "backup_plan_default";
            start_minute_utc: number;
            /** Format: date-time */
            updated_at: string;
            updated_by: string;
        } | {
            /** Format: date-time */
            anchor_at?: string;
            blocked_reason?: string;
            delivery?: string;
            enabled: boolean;
            interval_hours: number;
            repository_id?: string;
            revision: number;
            server_id: string;
            /** @enum {string} */
            source: "customer" | "backup_plan_default";
            start_minute_utc: number;
            /** Format: date-time */
            updated_at: string;
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_server_batches_id.submitServerBatchActionProductView_github.com_Ithildur_virtoka_internal_panel_api_v1_server_batches_id.submitServerBatchActionView_": {
            items: {
                error_code?: string;
                operation?: {
                    attention?: string;
                    /** Format: date-time */
                    created_at: string;
                    error_code?: string;
                    /** Format: date-time */
                    finished_at?: string;
                    id: string;
                    phase: string;
                    retry_of?: string;
                    /** @enum {string} */
                    secret_purpose?: "backup_repository_key" | "cloud_init" | "console" | "image_source" | "initial_credential" | "password_reset" | "rescue_credential";
                    server_id?: string;
                    /** Format: date-time */
                    started_at?: string;
                    /** @enum {string} */
                    state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
                    /** @enum {string} */
                    type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
                };
                reused?: boolean;
                server_id: string;
            }[];
        } | {
            items: {
                error_code?: string;
                operation?: {
                    actor: {
                        id: string;
                        /** @enum {string} */
                        kind: "api_token" | "system" | "user";
                        /** @enum {string} */
                        role: "administrator" | "operator" | "support" | "user" | "viewer" | "";
                    };
                    attention?: string;
                    binding_generation?: number;
                    cancellation_allowed: boolean;
                    /** Format: date-time */
                    created_at: string;
                    dispatch_count: number;
                    error_code?: string;
                    error_message?: string;
                    /** Format: date-time */
                    finished_at?: string;
                    id: string;
                    input: unknown;
                    input_digest: string;
                    phase: string;
                    provider_task_ref?: string;
                    resources: {
                        id: string;
                        /** @enum {string} */
                        kind: "authentication" | "availability_zone" | "backend" | "backup" | "backup_plan" | "backup_plan_revision" | "backup_repository" | "catalog_image" | "group" | "group_membership" | "host" | "host_network" | "image_revision" | "image_subscription" | "live_migration_session" | "maintenance" | "media_assignment" | "migration_retention" | "nic_policy" | "network" | "network_interface" | "object_endpoint" | "plan" | "plan_revision" | "provisioning_profile" | "profile_revision" | "provider" | "release" | "rescue_session" | "reverse_dns_provider" | "reverse_dns_record" | "server" | "server_delegation" | "storage_location" | "storage_pool" | "system_setting" | "usage_cycle" | "usage_ledger" | "user" | "volume";
                    }[];
                    retry_allowed: boolean;
                    retry_of?: string;
                    /** Format: date-time */
                    started_at?: string;
                    /** @enum {string} */
                    state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
                    /** @enum {string} */
                    type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
                };
                reused?: boolean;
                server_id: string;
            }[];
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.changeServerBackupScheduleProductView_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.changeServerBackupScheduleView_": {
            reused: boolean;
            schedule: {
                /** Format: date-time */
                anchor_at?: string;
                blocked_reason?: string;
                delivery?: string;
                enabled: boolean;
                interval_hours: number;
                repository_id?: string;
                revision: number;
                server_id: string;
                /** @enum {string} */
                source: "customer" | "backup_plan_default";
                start_minute_utc: number;
                /** Format: date-time */
                updated_at: string;
            };
        } | {
            reused: boolean;
            schedule: {
                /** Format: date-time */
                anchor_at?: string;
                backup_plan_revision_id: string;
                blocked_reason?: string;
                delivery?: string;
                enabled: boolean;
                interval_hours: number;
                repository_id?: string;
                revision: number;
                server_id: string;
                /** @enum {string} */
                source: "customer" | "backup_plan_default";
                start_minute_utc: number;
                /** Format: date-time */
                updated_at: string;
                updated_by: string;
            };
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.changeServerDestructiveLockView_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.changeServerStateView_": {
            reused: boolean;
            server: {
                /** Format: date-time */
                created_at: string;
                destructive_lock: boolean;
                id: string;
                name: string;
                number: number;
            };
        } | {
            reused: boolean;
            server: {
                /** @enum {string} */
                administrative_state: "enabled" | "held";
                availability_zone_id: string;
                /** Format: date-time */
                created_at: string;
                /** @enum {string} */
                created_at_source: "administrator_confirmed" | "platform" | "trusted_import";
                /** Format: date-time */
                deleted_at?: string;
                destructive_lock: boolean;
                id: string;
                /** @enum {string} */
                kind: "native_qemu" | "pve_lxc" | "pve_qemu";
                /** @enum {string} */
                lifecycle: "active" | "deleted" | "destroying" | "error" | "provisioning";
                name: string;
                number: number;
                suspended: boolean;
                tombstone_reason?: string;
                /** Format: date-time */
                updated_at: string;
            };
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.getServerAddressesView_github.com_Ithildur_virtoka_internal_nodeproto.ServerAddressesResponse_": {
            addresses: string[];
            /** Format: date-time */
            captured_at: string;
        } | {
            binding_generation: number;
            /** Format: date-time */
            captured_at: string;
            interfaces: {
                addresses: string[];
                mac?: string;
                name: string;
            }[];
            source: string;
            target: {
                incarnation_id: string;
                native?: {
                    domain_uuid: string;
                };
                pve?: {
                    /** @enum {string} */
                    guest_type: "lxc" | "qemu";
                    vmid: number;
                };
                server_id: string;
            };
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.hardwareChangesView_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.customerHardwareChange__github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.hardwareChangesView_github.com_Ithildur_virtoka_internal_domain.HardwareChange__": {
            items: {
                applying: boolean;
                changes?: {
                    after: unknown;
                    before: unknown;
                    /** @enum {string} */
                    effect: "live" | "reboot_required" | "stop_required";
                    field: string;
                }[];
                /** Format: date-time */
                created_at: string;
                device_index?: number;
                growth?: {
                    /** Format: uint64-decimal */
                    requested_size: `${bigint}`;
                };
                id: string;
                nic?: {
                    change: string;
                    firewall_enabled: boolean;
                };
                /** @enum {string} */
                type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
                volume?: {
                    change: string;
                    /** Format: uint64-decimal */
                    size_bytes?: `${bigint}`;
                };
            }[];
        } | {
            items: {
                applying: boolean;
                changes?: {
                    after: unknown;
                    before: unknown;
                    /** @enum {string} */
                    effect: "live" | "reboot_required" | "stop_required";
                    field: string;
                }[];
                configuration?: {
                    current_provider_revision: string;
                    current_revision: string;
                    desired: {
                        pve: {
                            /** @constant */
                            kind: "pve_qemu";
                            name: string;
                            pve_qemu: {
                                hardware?: {
                                    balloon: boolean;
                                    /** @enum {string} */
                                    machine_family: "q35" | "i440fx" | "virt";
                                    system_disk: {
                                        /** @enum {string} */
                                        bus: "virtio" | "scsi" | "sata";
                                        /** @enum {string} */
                                        cache: "none" | "writeback" | "writethrough" | "directsync" | "unsafe";
                                        discard: boolean;
                                        /** @enum {string} */
                                        io: "threads" | "native" | "io_uring";
                                        io_thread: boolean;
                                        ssd: boolean;
                                    };
                                };
                                qemu: {
                                    cpu_type: string;
                                    description?: string;
                                    guest_agent: boolean;
                                    /** Format: uint64-decimal */
                                    memory_bytes: `${bigint}`;
                                    on_boot: boolean;
                                    tags?: string[];
                                    vcpus: number;
                                };
                            };
                        } | {
                            /** @constant */
                            kind: "pve_lxc";
                            name: string;
                            pve_lxc: {
                                cores: number;
                                description?: string;
                                /** Format: uint64-decimal */
                                memory_bytes: `${bigint}`;
                                on_boot: boolean;
                                /** Format: uint64-decimal */
                                swap_bytes: `${bigint}`;
                                tags?: string[];
                            };
                        };
                    } | {
                        native: {
                            balloon: {
                                enabled: boolean;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                /** Format: uint64-decimal */
                                minimum_bytes?: `${bigint}`;
                                targeting_policy: string;
                            };
                            boot: {
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                order: ("media" | "system_disk")[];
                            };
                            console: {
                                access: string;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                protocol: string;
                                video: string;
                            };
                            controllers?: {
                                address?: string;
                                index: number;
                                io_thread?: number;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                model?: string;
                                type: string;
                            }[];
                            cpu: {
                                features?: {
                                    name: string;
                                    policy?: string;
                                }[];
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                mode: string;
                                model?: string;
                                topology: {
                                    clusters?: number;
                                    cores?: number;
                                    dies?: number;
                                    sockets?: number;
                                    threads?: number;
                                };
                            };
                            description?: string;
                            disks: {
                                address?: string;
                                bus: string;
                                cache: string;
                                device_index: number;
                                discard: boolean;
                                format: string;
                                io: string;
                                io_thread: boolean;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                qos: {
                                    /** Format: uint64-decimal */
                                    read_bps?: `${bigint}`;
                                    read_iops?: number;
                                    /** Format: uint64-decimal */
                                    write_bps?: `${bigint}`;
                                    write_iops?: number;
                                };
                                read_only: boolean;
                                role: string;
                                serial?: string;
                                ssd: boolean;
                                target: string;
                                volume_id: string;
                            }[];
                            firmware: {
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                nvram: boolean;
                                secure_boot: boolean;
                                tpm_model?: string;
                                tpm_version?: string;
                                type: string;
                            };
                            guest_agent: {
                                enabled: boolean;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                            };
                            hyper_v: {
                                enabled: boolean;
                                features?: string[];
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                            };
                            machine: {
                                architecture: string;
                                machine: string;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                            };
                            media?: {
                                address?: string;
                                bus: string;
                                device: string;
                                format?: string;
                                location_id?: string;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                object_path?: string;
                                source_kind: string;
                            }[];
                            name: string;
                            nics: {
                                address?: string;
                                bridge: string;
                                device_index: number;
                                filter_digest?: string;
                                mac: string;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                model: string;
                                nic_id: string;
                                rate: {
                                    egress: {
                                        /** Format: uint64-decimal */
                                        average_bps?: `${bigint}`;
                                        /** Format: uint64-decimal */
                                        burst_bytes?: `${bigint}`;
                                        /** Format: uint64-decimal */
                                        peak_bps?: `${bigint}`;
                                    };
                                    ingress: {
                                        /** Format: uint64-decimal */
                                        average_bps?: `${bigint}`;
                                        /** Format: uint64-decimal */
                                        burst_bytes?: `${bigint}`;
                                        /** Format: uint64-decimal */
                                        peak_bps?: `${bigint}`;
                                    };
                                    queues?: number;
                                };
                                target: string;
                                virtfusion_policy_digest?: string;
                                vlan_id?: number;
                            }[];
                            on_boot: boolean;
                            os_init: {
                                data_source: string;
                                kind: string;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                            };
                            resources: {
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                /** Format: uint64-decimal */
                                memory_bytes: `${bigint}`;
                                /** Format: uint64-decimal */
                                memory_maximum_bytes: `${bigint}`;
                                vcpus: number;
                                vcpus_maximum: number;
                            };
                            schema_version: number;
                            security: {
                                isolation: string;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                nic_policy: string;
                            };
                            tags?: string[];
                            unknown?: {
                                artifact_set_digest: string;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                            };
                        };
                    };
                    expected_pending_id?: string;
                    plan_digest: string;
                };
                /** Format: date-time */
                created_at: string;
                device_index?: number;
                growth?: {
                    /** Format: uint64-decimal */
                    requested_size: `${bigint}`;
                    volume_id: string;
                };
                id: string;
                media_target?: {
                    image_revision_id?: string;
                    slot: number;
                };
                nic?: {
                    assignment_id?: string;
                    change: string;
                    firewall_enabled: boolean;
                    ipv4_block_allocation_id?: string;
                    ipv4_prefix_id?: string;
                    ipv4_unit_prefix?: string;
                    ipv6_delegation_prefix_id?: string;
                    ipv6_prefix_id?: string;
                    network_id?: string;
                    nic_id?: string;
                    rate: {
                        egress: {
                            /** Format: uint64-decimal */
                            average_bps?: `${bigint}`;
                            /** Format: uint64-decimal */
                            burst_bytes?: `${bigint}`;
                            /** Format: uint64-decimal */
                            peak_bps?: `${bigint}`;
                        };
                        ingress: {
                            /** Format: uint64-decimal */
                            average_bps?: `${bigint}`;
                            /** Format: uint64-decimal */
                            burst_bytes?: `${bigint}`;
                            /** Format: uint64-decimal */
                            peak_bps?: `${bigint}`;
                        };
                        queues?: number;
                    };
                };
                nic_target?: {
                    addresses: string[];
                    firewall_enabled: boolean;
                    ipv4_blocks: string[];
                    ipv4_prefix_id?: string;
                    ipv4_units: string[];
                    ipv6_delegation_prefix_id?: string;
                    ipv6_prefix_id?: string;
                    network_id: string;
                    nic_id?: string;
                    present: boolean;
                };
                /** @enum {string} */
                type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
                volume?: {
                    change: string;
                    /** @enum {string} */
                    delete_mode?: "discard" | "logical";
                    device_index?: number;
                    /** Format: uint64-decimal */
                    size_bytes?: `${bigint}`;
                    storage: {
                        storage_location_id?: string;
                        storage_pool_id?: string;
                    };
                    volume_id?: string;
                };
                volume_target?: {
                    attached: boolean;
                    /** @enum {string} */
                    delete_mode?: "discard" | "logical";
                    present: boolean;
                    /** Format: uint64-decimal */
                    size_bytes: `${bigint}`;
                    storage: {
                        storage_location_id?: string;
                        storage_pool_id?: string;
                    };
                    volume_id?: string;
                };
            }[];
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.listServerReverseDNSProductView_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.listServerReverseDNSView_": {
            items: {
                address: string;
                applied_at?: string;
                assignment_id: string;
                error_code?: string;
                generation: number;
                hostname: string;
                requested_at: string;
                /** @enum {string} */
                state: "applied" | "applying" | "failed" | "pending" | "rejected" | "superseded";
            }[];
        } | {
            items: {
                address: string;
                /** Format: date-time */
                applied_at?: string;
                assignment_id: string;
                /** Format: date-time */
                attempted_at?: string;
                error_code?: string;
                generation: number;
                hostname: string;
                id: string;
                nic_id: string;
                provider_id: string;
                /** Format: date-time */
                requested_at: string;
                requested_by: string;
                requested_by_name: string;
                review_reason?: string;
                /** Format: date-time */
                reviewed_at?: string;
                reviewed_by?: string;
                server_id: string;
                server_name: string;
                /** @enum {string} */
                state: "applied" | "applying" | "failed" | "pending" | "rejected" | "superseded";
            }[];
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.reinstallActionInput_github.com_Ithildur_virtoka_internal_panel_routing.Either_github.com_Ithildur_virtoka_internal_domain.EnterRescueIntent_github.com_Ithildur_virtoka_internal_panel_routing.Either_github.com_Ithildur_virtoka_internal_domain.MigrateServerIntent_struct______": {
            format_all_disks?: boolean;
            image_id: string;
            password?: string;
            ssh_key_ids?: string[];
            timezone?: string;
        } | ({
            image_revision_id: string;
        } | ({
            allow_ip_change?: boolean;
            expected_revision: string;
            /** @enum {string} */
            mode: "cold" | "hybrid" | "offline" | "online" | "restart";
            preserve_ip: boolean;
            target_host_id: number;
        } | Record<string, never>));
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.requestServerReverseDNSProductView_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.requestServerReverseDNSView_": {
            record: {
                address: string;
                applied_at?: string;
                assignment_id: string;
                error_code?: string;
                generation: number;
                hostname: string;
                requested_at: string;
                /** @enum {string} */
                state: "applied" | "applying" | "failed" | "pending" | "rejected" | "superseded";
            };
            reused: boolean;
        } | {
            record: {
                address: string;
                /** Format: date-time */
                applied_at?: string;
                assignment_id: string;
                /** Format: date-time */
                attempted_at?: string;
                error_code?: string;
                generation: number;
                hostname: string;
                id: string;
                nic_id: string;
                provider_id: string;
                /** Format: date-time */
                requested_at: string;
                requested_by: string;
                requested_by_name: string;
                review_reason?: string;
                /** Format: date-time */
                reviewed_at?: string;
                reviewed_by?: string;
                server_id: string;
                server_name: string;
                /** @enum {string} */
                state: "applied" | "applying" | "failed" | "pending" | "rejected" | "superseded";
            };
            reused: boolean;
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverDetail_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverProductDetail_": {
            access?: {
                actions?: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
                delegation_id?: string;
                group_id?: string;
                group_name?: string;
                kind: string;
                membership_id?: string;
            }[];
            allocation?: {
                bandwidth?: {
                    /** Format: uint64-decimal */
                    egress_bps: `${bigint}`;
                    /** Format: uint64-decimal */
                    ingress_bps: `${bigint}`;
                };
                /** Format: uint64-decimal */
                disk_bytes?: `${bigint}`;
                /** Format: uint64-decimal */
                memory_bytes?: `${bigint}`;
                vcpus?: number;
            };
            allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
            availability_zone_name: string;
            backup_schedule_available?: boolean;
            console_requires_start?: boolean;
            credential?: {
                /** Format: date-time */
                applied_at: string;
                binding_generation: number;
                /** Format: date-time */
                created_at: string;
                /** @enum {string} */
                purpose: "backup_repository_key" | "cloud_init" | "console" | "image_source" | "initial_credential" | "password_reset" | "rescue_credential";
                server_id: string;
                source_operation_id: string;
                username: string;
            };
            hardware_changes_deferred?: boolean;
            host_id?: number;
            host_name?: string;
            installation_pending: boolean;
            metrics?: {
                cpu_basis_points: number;
                disk_read_bytes_per_second: number;
                disk_read_operations_per_second: number;
                /** Format: uint64-decimal */
                disk_used_bytes: `${bigint}`;
                disk_write_bytes_per_second: number;
                disk_write_operations_per_second: number;
                /** Format: uint64-decimal */
                memory_used_bytes: `${bigint}`;
                rx_bits_per_second: number;
                tx_bits_per_second: number;
            };
            /** Format: date-time */
            metrics_at?: string;
            migration?: {
                /** @enum {string} */
                auto_start?: "failed" | "succeeded";
                /** Format: date-time */
                created_at: string;
                state: string;
            };
            owner_id: string;
            owner_name: string;
            plan_revision_id: string;
            /** @enum {string} */
            power_state: "paused" | "running" | "stopped" | "unknown";
            primary_ip?: string;
            product_configuration?: {
                /** Format: uint64-decimal */
                memory_bytes: `${bigint}`;
                vcpus: number;
            };
            provider_id?: string;
            provider_name?: string;
            /** @enum {string} */
            provider_profile?: "native_qemu" | "pve" | "virtfusion";
            remote_console_supported?: boolean;
            rescue?: {
                /** Format: date-time */
                activated_at?: string;
                /** Format: date-time */
                expires_at: string;
                /** @enum {string} */
                state: "active" | "closed" | "entering" | "exiting" | "expired" | "failed" | "uncertain";
            };
            serial_console_supported?: boolean;
            server: {
                /** @enum {string} */
                administrative_state: "enabled" | "held";
                availability_zone_id: string;
                /** Format: date-time */
                created_at: string;
                /** @enum {string} */
                created_at_source: "administrator_confirmed" | "platform" | "trusted_import";
                /** Format: date-time */
                deleted_at?: string;
                destructive_lock: boolean;
                id: string;
                /** @enum {string} */
                kind: "native_qemu" | "pve_lxc" | "pve_qemu";
                /** @enum {string} */
                lifecycle: "active" | "deleted" | "destroying" | "error" | "provisioning";
                name: string;
                number: number;
                suspended: boolean;
                tombstone_reason?: string;
                /** Format: date-time */
                updated_at: string;
            };
            stale: boolean;
            traffic?: {
                /** Format: uint64-decimal */
                counted_bytes: `${bigint}`;
                /** Format: date-time */
                ends_at: string;
                /** Format: uint64-decimal */
                included_bytes: `${bigint}`;
            };
            usage_readiness?: {
                /** Format: date-time */
                activated_at?: string;
                /** Format: date-time */
                evaluated_at: string;
                generation: number;
                nics: {
                    meter_source_id?: string;
                    nic_id: string;
                }[];
                /** @enum {string} */
                reason?: "activation_pending" | "binding_missing" | "meter_source_pending";
                /** Format: date-time */
                requested_at: string;
                server_id: string;
                /** @enum {string} */
                state: "blocked" | "ready";
            };
        } | {
            access?: {
                actions?: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
                delegation_id?: string;
                group_id?: string;
                group_name?: string;
                kind: string;
                membership_id?: string;
            }[];
            allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
            backup_schedule_available?: boolean;
            console_requires_start?: boolean;
            credential?: {
                /** Format: date-time */
                applied_at: string;
                binding_generation: number;
                /** Format: date-time */
                created_at: string;
                /** @enum {string} */
                purpose: "backup_repository_key" | "cloud_init" | "console" | "image_source" | "initial_credential" | "password_reset" | "rescue_credential";
                server_id: string;
                source_operation_id: string;
                username: string;
            };
            hardware_changes_deferred?: boolean;
            installation_pending: boolean;
            metrics?: {
                cpu_basis_points: number;
                disk_read_bytes_per_second: number;
                disk_read_operations_per_second: number;
                /** Format: uint64-decimal */
                disk_used_bytes: `${bigint}`;
                disk_write_bytes_per_second: number;
                disk_write_operations_per_second: number;
                /** Format: uint64-decimal */
                memory_used_bytes: `${bigint}`;
                rx_bits_per_second: number;
                tx_bits_per_second: number;
            };
            /** Format: date-time */
            metrics_at?: string;
            migration?: {
                /** @enum {string} */
                auto_start?: "failed" | "succeeded";
                /** Format: date-time */
                created_at: string;
                state: string;
            };
            owner_id: string;
            owner_name: string;
            /** @enum {string} */
            power_state: "paused" | "running" | "stopped" | "unknown";
            primary_ip?: string;
            product_configuration?: {
                /** Format: uint64-decimal */
                memory_bytes: `${bigint}`;
                vcpus: number;
            };
            remote_console_supported?: boolean;
            rescue?: {
                /** Format: date-time */
                activated_at?: string;
                /** Format: date-time */
                expires_at: string;
                /** @enum {string} */
                state: "active" | "closed" | "entering" | "exiting" | "expired" | "failed" | "uncertain";
            };
            serial_console_supported?: boolean;
            server: {
                /** Format: date-time */
                created_at: string;
                destructive_lock: boolean;
                id: string;
                name: string;
                number: number;
            };
            stale: boolean;
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.submitServerActionView_github.com_Ithildur_virtoka_internal_panel_httpresource.OperationSubmission_": {
            /** @enum {string} */
            continuation: "backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow";
            operation: {
                actor: {
                    id: string;
                    /** @enum {string} */
                    kind: "api_token" | "system" | "user";
                    /** @enum {string} */
                    role: "administrator" | "operator" | "support" | "user" | "viewer" | "";
                };
                attention?: string;
                binding_generation?: number;
                cancellation_allowed: boolean;
                /** Format: date-time */
                created_at: string;
                dispatch_count: number;
                error_code?: string;
                error_message?: string;
                /** Format: date-time */
                finished_at?: string;
                id: string;
                input: unknown;
                input_digest: string;
                phase: string;
                provider_task_ref?: string;
                resources: {
                    id: string;
                    /** @enum {string} */
                    kind: "authentication" | "availability_zone" | "backend" | "backup" | "backup_plan" | "backup_plan_revision" | "backup_repository" | "catalog_image" | "group" | "group_membership" | "host" | "host_network" | "image_revision" | "image_subscription" | "live_migration_session" | "maintenance" | "media_assignment" | "migration_retention" | "nic_policy" | "network" | "network_interface" | "object_endpoint" | "plan" | "plan_revision" | "provisioning_profile" | "profile_revision" | "provider" | "release" | "rescue_session" | "reverse_dns_provider" | "reverse_dns_record" | "server" | "server_delegation" | "storage_location" | "storage_pool" | "system_setting" | "usage_cycle" | "usage_ledger" | "user" | "volume";
                }[];
                retry_allowed: boolean;
                retry_of?: string;
                /** Format: date-time */
                started_at?: string;
                /** @enum {string} */
                state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
                /** @enum {string} */
                type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
            } | {
                attention?: string;
                /** Format: date-time */
                created_at: string;
                error_code?: string;
                /** Format: date-time */
                finished_at?: string;
                id: string;
                phase: string;
                retry_of?: string;
                /** @enum {string} */
                secret_purpose?: "backup_repository_key" | "cloud_init" | "console" | "image_source" | "initial_credential" | "password_reset" | "rescue_credential";
                server_id?: string;
                /** Format: date-time */
                started_at?: string;
                /** @enum {string} */
                state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
                /** @enum {string} */
                type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
            };
            reused: boolean;
        } | {
            operation: {
                actor: {
                    id: string;
                    /** @enum {string} */
                    kind: "api_token" | "system" | "user";
                    /** @enum {string} */
                    role: "administrator" | "operator" | "support" | "user" | "viewer" | "";
                };
                attention?: string;
                binding_generation?: number;
                cancellation_allowed: boolean;
                /** Format: date-time */
                created_at: string;
                dispatch_count: number;
                error_code?: string;
                error_message?: string;
                /** Format: date-time */
                finished_at?: string;
                id: string;
                input: unknown;
                input_digest: string;
                phase: string;
                provider_task_ref?: string;
                resources: {
                    id: string;
                    /** @enum {string} */
                    kind: "authentication" | "availability_zone" | "backend" | "backup" | "backup_plan" | "backup_plan_revision" | "backup_repository" | "catalog_image" | "group" | "group_membership" | "host" | "host_network" | "image_revision" | "image_subscription" | "live_migration_session" | "maintenance" | "media_assignment" | "migration_retention" | "nic_policy" | "network" | "network_interface" | "object_endpoint" | "plan" | "plan_revision" | "provisioning_profile" | "profile_revision" | "provider" | "release" | "rescue_session" | "reverse_dns_provider" | "reverse_dns_record" | "server" | "server_delegation" | "storage_location" | "storage_pool" | "system_setting" | "usage_cycle" | "usage_ledger" | "user" | "volume";
                }[];
                retry_allowed: boolean;
                retry_of?: string;
                /** Format: date-time */
                started_at?: string;
                /** @enum {string} */
                state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
                /** @enum {string} */
                type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
            } | {
                attention?: string;
                /** Format: date-time */
                created_at: string;
                error_code?: string;
                /** Format: date-time */
                finished_at?: string;
                id: string;
                phase: string;
                retry_of?: string;
                /** @enum {string} */
                secret_purpose?: "backup_repository_key" | "cloud_init" | "console" | "image_source" | "initial_credential" | "password_reset" | "rescue_credential";
                server_id?: string;
                /** Format: date-time */
                started_at?: string;
                /** @enum {string} */
                state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
                /** @enum {string} */
                type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
            };
            reused: boolean;
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_usage.usageCycleView_github.com_Ithildur_virtoka_internal_domain.UsageCycleDetail_": {
            cycle: {
                /** Format: uint64-decimal */
                counted_bytes: `${bigint}`;
                cycle_months: number;
                /** @enum {string} */
                direction: "both" | "egress" | "ingress";
                /** Format: uint64-decimal */
                egress_bytes: `${bigint}`;
                /** Format: date-time */
                ends_at: string;
                /** @enum {string} */
                enforcement: "disconnect" | "none" | "rate_limit";
                enforcement_rate_kbps: number;
                /** Format: date-time */
                finalized_at?: string;
                id: string;
                /** Format: uint64-decimal */
                included_bytes: `${bigint}`;
                /** Format: uint64-decimal */
                ingress_bytes: `${bigint}`;
                /** Format: uint64-decimal */
                overage_bytes: `${bigint}`;
                owner_id: string;
                owner_name: string;
                plan_name: string;
                /** Format: date-time */
                quota_applied_at?: string;
                /** Format: uint64-decimal */
                quota_counted_bytes: `${bigint}`;
                quota_enforced: boolean;
                /** Format: date-time */
                quota_observed_at?: string;
                quota_reached_thresholds: number[];
                /** Format: date-time */
                scheduled_end_at: string;
                server_id: string;
                server_name: string;
                /** Format: date-time */
                started_at: string;
                /** @enum {string} */
                state: "closing" | "finalized" | "open" | "ready";
                warning_thresholds_basis_points: number[];
            };
        } | {
            adjustments: {
                actor: {
                    id: string;
                    /** @enum {string} */
                    kind: "api_token" | "system" | "user";
                    /** @enum {string} */
                    role: "administrator" | "operator" | "support" | "user" | "viewer" | "";
                };
                /** Format: date-time */
                created_at: string;
                cycle_id: string;
                egress_bytes_delta: {
                    /** Format: uint64-decimal */
                    magnitude: `${bigint}`;
                    negative: boolean;
                };
                id: string;
                ingress_bytes_delta: {
                    /** Format: uint64-decimal */
                    magnitude: `${bigint}`;
                    negative: boolean;
                };
                reason: string;
                referenced_record?: {
                    host_id: number;
                    installation_id: string;
                    sequence: number;
                };
            }[];
            cycle: {
                /** Format: uint64-decimal */
                counted_bytes: `${bigint}`;
                cycle_months: number;
                /** @enum {string} */
                direction: "both" | "egress" | "ingress";
                /** Format: uint64-decimal */
                egress_bytes: `${bigint}`;
                /** Format: date-time */
                ends_at: string;
                /** @enum {string} */
                enforcement: "disconnect" | "none" | "rate_limit";
                enforcement_rate_kbps: number;
                entitlement_id: string;
                /** Format: date-time */
                finalized_at?: string;
                id: string;
                /** Format: uint64-decimal */
                included_bytes: `${bigint}`;
                /** Format: uint64-decimal */
                ingress_bytes: `${bigint}`;
                /** Format: uint64-decimal */
                overage_bytes: `${bigint}`;
                owner_id: string;
                owner_name: string;
                plan_name: string;
                plan_revision_id: string;
                plan_revision_number: number;
                quota_active_sources: number;
                /** Format: date-time */
                quota_applied_at?: string;
                quota_binding_generation: number;
                /** Format: uint64-decimal */
                quota_counted_bytes: `${bigint}`;
                quota_enforced: boolean;
                quota_error_code?: string;
                /** Format: date-time */
                quota_observed_at?: string;
                quota_reached_thresholds: number[];
                /** Format: date-time */
                scheduled_end_at: string;
                server_id: string;
                server_name: string;
                /** Format: date-time */
                started_at: string;
                /** @enum {string} */
                state: "closing" | "finalized" | "open" | "ready";
                traffic_policy_host_name: string;
                traffic_policy_revision: number;
                warning_thresholds_basis_points: number[];
            };
            line_items: {
                adjustment_id?: string;
                /** Format: date-time */
                created_at: string;
                cycle_id: string;
                id: string;
                kind: string;
                quantity: {
                    /** Format: uint64-decimal */
                    magnitude: `${bigint}`;
                    negative: boolean;
                };
            }[];
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_control.NativeImportPreview_github.com_Ithildur_virtoka_internal_panel_control.PVEImportPreview_": {
            candidate: {
                artifact_set_digest: string;
                configuration_digest: string;
                /** Format: date-time */
                created_at: string;
                domain_uuid: string;
                /** Format: date-time */
                expires_at: string;
                host_id: number;
                id: string;
                inventory_id: string;
                live_configuration_digest?: string;
                observation: {
                    artifact_set_digest: string;
                    autostart: boolean;
                    configuration_digest: string;
                    configuration_supported: boolean;
                    console_available: boolean;
                    description?: string;
                    disks: {
                        address?: string;
                        /** Format: uint64-decimal */
                        allocation_bytes: `${bigint}`;
                        backing_chain?: {
                            format: string;
                            location_id: string;
                            object_path: string;
                            /** Format: uint64-decimal */
                            virtual_bytes: `${bigint}`;
                        }[];
                        /** @enum {string} */
                        backing_state: "mapped" | "none" | "protected";
                        bitmaps?: {
                            flags?: string[];
                            granularity: number;
                            name: string;
                        }[];
                        bus: string;
                        cache?: string;
                        /** Format: uint64-decimal */
                        capacity_bytes: `${bigint}`;
                        device: string;
                        discard: boolean;
                        driver_format?: string;
                        format?: string;
                        io?: string;
                        io_thread: boolean;
                        location_id?: string;
                        management: {
                            /** @enum {string} */
                            level: "canonical" | "compatible" | "preserved_only";
                            reason?: string;
                        };
                        object_id?: string;
                        object_path?: string;
                        protected_permissions: boolean;
                        qos: {
                            /** Format: uint64-decimal */
                            read_bps?: `${bigint}`;
                            read_iops?: number;
                            /** Format: uint64-decimal */
                            write_bps?: `${bigint}`;
                            write_iops?: number;
                        };
                        read_only: boolean;
                        serial?: string;
                        source_kind: string;
                        ssd: boolean;
                        volume_id?: string;
                    }[];
                    domain_uuid: string;
                    live?: {
                        disks: {
                            address?: string;
                            /** Format: uint64-decimal */
                            allocation_bytes: `${bigint}`;
                            backing_chain?: {
                                format: string;
                                location_id: string;
                                object_path: string;
                                /** Format: uint64-decimal */
                                virtual_bytes: `${bigint}`;
                            }[];
                            /** @enum {string} */
                            backing_state: "mapped" | "none" | "protected";
                            bitmaps?: {
                                flags?: string[];
                                granularity: number;
                                name: string;
                            }[];
                            bus: string;
                            cache?: string;
                            /** Format: uint64-decimal */
                            capacity_bytes: `${bigint}`;
                            device: string;
                            discard: boolean;
                            driver_format?: string;
                            format?: string;
                            io?: string;
                            io_thread: boolean;
                            location_id?: string;
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                            object_id?: string;
                            object_path?: string;
                            protected_permissions: boolean;
                            qos: {
                                /** Format: uint64-decimal */
                                read_bps?: `${bigint}`;
                                read_iops?: number;
                                /** Format: uint64-decimal */
                                write_bps?: `${bigint}`;
                                write_iops?: number;
                            };
                            read_only: boolean;
                            serial?: string;
                            source_kind: string;
                            ssd: boolean;
                            volume_id?: string;
                        }[];
                        media?: {
                            address?: string;
                            bus: string;
                            device: string;
                            format?: string;
                            location_id?: string;
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                            object_id?: string;
                            object_path?: string;
                            protected_permissions: boolean;
                            source_kind: string;
                        }[];
                        nics: {
                            address?: string;
                            bridge?: string;
                            device_index: number;
                            filter_digest?: string;
                            mac: string;
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                            meter: {
                                /** @enum {string} */
                                calibration_id?: "native_qemu_tap_bridge_v1" | "pve_lxc_veth_bridge_v1" | "pve_qemu_tap_bridge_v1";
                                reason?: string;
                                /** @enum {string} */
                                state: "blocked" | "pending" | "ready";
                            };
                            model: string;
                            nic_id?: string;
                            rate: {
                                egress: {
                                    /** Format: uint64-decimal */
                                    average_bps?: `${bigint}`;
                                    /** Format: uint64-decimal */
                                    burst_bytes?: `${bigint}`;
                                    /** Format: uint64-decimal */
                                    peak_bps?: `${bigint}`;
                                };
                                ingress: {
                                    /** Format: uint64-decimal */
                                    average_bps?: `${bigint}`;
                                    /** Format: uint64-decimal */
                                    burst_bytes?: `${bigint}`;
                                    /** Format: uint64-decimal */
                                    peak_bps?: `${bigint}`;
                                };
                                queues?: number;
                            };
                            source_kind: string;
                            target?: string;
                            virtfusion_ips?: {
                                address: string;
                                delegation?: string;
                                gateway?: string;
                                routed_ipv6?: string[];
                            }[];
                            virtfusion_policy_digest?: string;
                            vlan_id?: number;
                        }[];
                        observed: {
                            boot: {
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                order: string[];
                            };
                            console: {
                                loopback: boolean;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                protocol?: string;
                                video?: string;
                            };
                            controllers?: {
                                address?: string;
                                index: number;
                                io_thread?: number;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                model?: string;
                                type: string;
                            }[];
                            cpu: {
                                features?: {
                                    name: string;
                                    policy?: string;
                                }[];
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                mode?: string;
                                model?: string;
                                topology: {
                                    clusters?: number;
                                    cores?: number;
                                    dies?: number;
                                    sockets?: number;
                                    threads?: number;
                                };
                            };
                            firmware: {
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                nvram: boolean;
                                secure_boot: boolean;
                                tpm_model?: string;
                                tpm_version?: string;
                                type: string;
                            };
                            guest_agent: boolean;
                            hyper_v: {
                                enabled: boolean;
                                features?: string[];
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                            };
                            machine: {
                                architecture: string;
                                machine: string;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                            };
                            resources: {
                                balloon_model?: string;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                /** Format: uint64-decimal */
                                memory_current_bytes: `${bigint}`;
                                /** Format: uint64-decimal */
                                memory_maximum_bytes: `${bigint}`;
                                vcpus_current: number;
                                vcpus_maximum: number;
                            };
                            security: {
                                artifact_only: boolean;
                                isolation: string;
                                management: {
                                    /** @enum {string} */
                                    level: "canonical" | "compatible" | "preserved_only";
                                    reason?: string;
                                };
                                nic_policy: string;
                            };
                        };
                    };
                    live_configuration_digest?: string;
                    marker?: {
                        generation: number;
                        incarnation_id: string;
                        server_id: string;
                    };
                    /** @enum {string} */
                    marker_state: "absent" | "conflict" | "valid";
                    media?: {
                        address?: string;
                        bus: string;
                        device: string;
                        format?: string;
                        location_id?: string;
                        management: {
                            /** @enum {string} */
                            level: "canonical" | "compatible" | "preserved_only";
                            reason?: string;
                        };
                        object_id?: string;
                        object_path?: string;
                        protected_permissions: boolean;
                        source_kind: string;
                    }[];
                    /** Format: uint64-decimal */
                    memory_bytes: `${bigint}`;
                    name: string;
                    nics: {
                        address?: string;
                        bridge?: string;
                        device_index: number;
                        filter_digest?: string;
                        mac: string;
                        management: {
                            /** @enum {string} */
                            level: "canonical" | "compatible" | "preserved_only";
                            reason?: string;
                        };
                        meter: {
                            /** @enum {string} */
                            calibration_id?: "native_qemu_tap_bridge_v1" | "pve_lxc_veth_bridge_v1" | "pve_qemu_tap_bridge_v1";
                            reason?: string;
                            /** @enum {string} */
                            state: "blocked" | "pending" | "ready";
                        };
                        model: string;
                        nic_id?: string;
                        rate: {
                            egress: {
                                /** Format: uint64-decimal */
                                average_bps?: `${bigint}`;
                                /** Format: uint64-decimal */
                                burst_bytes?: `${bigint}`;
                                /** Format: uint64-decimal */
                                peak_bps?: `${bigint}`;
                            };
                            ingress: {
                                /** Format: uint64-decimal */
                                average_bps?: `${bigint}`;
                                /** Format: uint64-decimal */
                                burst_bytes?: `${bigint}`;
                                /** Format: uint64-decimal */
                                peak_bps?: `${bigint}`;
                            };
                            queues?: number;
                        };
                        source_kind: string;
                        target?: string;
                        virtfusion_ips?: {
                            address: string;
                            delegation?: string;
                            gateway?: string;
                            routed_ipv6?: string[];
                        }[];
                        virtfusion_policy_digest?: string;
                        vlan_id?: number;
                    }[];
                    observed: {
                        boot: {
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                            order: string[];
                        };
                        console: {
                            loopback: boolean;
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                            protocol?: string;
                            video?: string;
                        };
                        controllers?: {
                            address?: string;
                            index: number;
                            io_thread?: number;
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                            model?: string;
                            type: string;
                        }[];
                        cpu: {
                            features?: {
                                name: string;
                                policy?: string;
                            }[];
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                            mode?: string;
                            model?: string;
                            topology: {
                                clusters?: number;
                                cores?: number;
                                dies?: number;
                                sockets?: number;
                                threads?: number;
                            };
                        };
                        firmware: {
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                            nvram: boolean;
                            secure_boot: boolean;
                            tpm_model?: string;
                            tpm_version?: string;
                            type: string;
                        };
                        guest_agent: boolean;
                        hyper_v: {
                            enabled: boolean;
                            features?: string[];
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                        };
                        machine: {
                            architecture: string;
                            machine: string;
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                        };
                        resources: {
                            balloon_model?: string;
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                            /** Format: uint64-decimal */
                            memory_current_bytes: `${bigint}`;
                            /** Format: uint64-decimal */
                            memory_maximum_bytes: `${bigint}`;
                            vcpus_current: number;
                            vcpus_maximum: number;
                        };
                        security: {
                            artifact_only: boolean;
                            isolation: string;
                            management: {
                                /** @enum {string} */
                                level: "canonical" | "compatible" | "preserved_only";
                                reason?: string;
                            };
                            nic_policy: string;
                        };
                    };
                    /** @enum {string} */
                    power: "paused" | "running" | "stopped" | "unknown";
                    provider_dependency_digest: string;
                    source_expression: {
                        evidence_digest?: string;
                        /** @enum {string} */
                        state: "platform_explicit" | "trusted_import" | "source_expression_unavailable";
                    };
                    suspended: boolean;
                    tags?: string[];
                    title?: string;
                    unknown_provider_configuration: boolean;
                    vcpus: number;
                    virtfusion_native_filters?: boolean;
                    virtfusion_rules_readable?: boolean;
                    virtfusion_rules_unsupported?: boolean;
                    virtfusion_version?: number;
                };
                operation_id?: string;
                provider_id: string;
                state: string;
                /** Format: date-time */
                updated_at: string;
            };
            network_options: {
                counts_toward_allowance: boolean;
                device_index: number;
                /** @enum {string} */
                kind: "management" | "private" | "public" | "transfer";
                name: string;
                network_id: string;
            }[];
            resources: {
                /** Format: uint64-decimal */
                memory_bytes: `${bigint}`;
                nics: number;
                /** Format: uint64-decimal */
                storage_bytes: `${bigint}`;
                vcpus: number;
            };
        } | {
            candidate: {
                display_name: string;
                host_id: number;
                inventory_id: string;
                /** @enum {string} */
                kind: "native_qemu" | "pve_lxc" | "pve_qemu";
                /** Format: date-time */
                observed_at: string;
                provider_id: string;
                pve: {
                    /** @enum {string} */
                    guest_type: "lxc" | "qemu";
                    vmid: number;
                };
            };
            inspection: {
                /** Format: date-time */
                captured_at: string;
                configuration_digest: string;
                disks: {
                    backend_object_id: string;
                    device: string;
                    role: string;
                    /** Format: uint64-decimal */
                    size_bytes: `${bigint}`;
                    storage: string;
                }[];
                name: string;
                nics: {
                    bridge: string;
                    device_index: number;
                    firewall: boolean;
                    mac: string;
                    queues?: number;
                    /** Format: uint64-decimal */
                    rate_limit_bps: `${bigint}`;
                    vlan_id?: number;
                }[];
                node_name: string;
                /** @enum {string} */
                power: "paused" | "running" | "stopped" | "unknown";
                request: {
                    /** @enum {string} */
                    guest_type: "lxc" | "qemu";
                    vmid: number;
                };
                spec: {
                    /** @constant */
                    kind: "pve_qemu";
                    name: string;
                    pve_qemu: {
                        hardware?: {
                            balloon: boolean;
                            /** @enum {string} */
                            machine_family: "q35" | "i440fx" | "virt";
                            system_disk: {
                                /** @enum {string} */
                                bus: "virtio" | "scsi" | "sata";
                                /** @enum {string} */
                                cache: "none" | "writeback" | "writethrough" | "directsync" | "unsafe";
                                discard: boolean;
                                /** @enum {string} */
                                io: "threads" | "native" | "io_uring";
                                io_thread: boolean;
                                ssd: boolean;
                            };
                        };
                        qemu: {
                            cpu_type: string;
                            description?: string;
                            guest_agent: boolean;
                            /** Format: uint64-decimal */
                            memory_bytes: `${bigint}`;
                            on_boot: boolean;
                            tags?: string[];
                            vcpus: number;
                        };
                    };
                } | {
                    /** @constant */
                    kind: "pve_lxc";
                    name: string;
                    pve_lxc: {
                        cores: number;
                        description?: string;
                        /** Format: uint64-decimal */
                        memory_bytes: `${bigint}`;
                        on_boot: boolean;
                        /** Format: uint64-decimal */
                        swap_bytes: `${bigint}`;
                        tags?: string[];
                    };
                };
            };
            network_options: {
                counts_toward_allowance: boolean;
                device_index: number;
                /** @enum {string} */
                kind: "management" | "private" | "public" | "transfer";
                name: string;
                network_id: string;
            }[];
            resources: {
                /** Format: uint64-decimal */
                memory_bytes: `${bigint}`;
                nics: number;
                /** Format: uint64-decimal */
                storage_bytes: `${bigint}`;
                vcpus: number;
            };
            storage_options: {
                device: string;
                name: string;
                pool_id: string;
                shared: boolean;
            }[];
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.Operation__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_httpresource.ServerProductOperation__": {
            items: {
                actor: {
                    id: string;
                    /** @enum {string} */
                    kind: "api_token" | "system" | "user";
                    /** @enum {string} */
                    role: "administrator" | "operator" | "support" | "user" | "viewer" | "";
                };
                attention?: string;
                binding_generation?: number;
                cancellation_allowed: boolean;
                /** Format: date-time */
                created_at: string;
                dispatch_count: number;
                error_code?: string;
                error_message?: string;
                /** Format: date-time */
                finished_at?: string;
                id: string;
                input: unknown;
                input_digest: string;
                phase: string;
                provider_task_ref?: string;
                resources: {
                    id: string;
                    /** @enum {string} */
                    kind: "authentication" | "availability_zone" | "backend" | "backup" | "backup_plan" | "backup_plan_revision" | "backup_repository" | "catalog_image" | "group" | "group_membership" | "host" | "host_network" | "image_revision" | "image_subscription" | "live_migration_session" | "maintenance" | "media_assignment" | "migration_retention" | "nic_policy" | "network" | "network_interface" | "object_endpoint" | "plan" | "plan_revision" | "provisioning_profile" | "profile_revision" | "provider" | "release" | "rescue_session" | "reverse_dns_provider" | "reverse_dns_record" | "server" | "server_delegation" | "storage_location" | "storage_pool" | "system_setting" | "usage_cycle" | "usage_ledger" | "user" | "volume";
                }[];
                retry_allowed: boolean;
                retry_of?: string;
                /** Format: date-time */
                started_at?: string;
                /** @enum {string} */
                state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
                /** @enum {string} */
                type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
            }[];
            next_cursor?: string;
        } | {
            items: {
                attention?: string;
                /** Format: date-time */
                created_at: string;
                error_code?: string;
                /** Format: date-time */
                finished_at?: string;
                id: string;
                phase: string;
                retry_of?: string;
                /** @enum {string} */
                secret_purpose?: "backup_repository_key" | "cloud_init" | "console" | "image_source" | "initial_credential" | "password_reset" | "rescue_credential";
                server_id?: string;
                /** Format: date-time */
                started_at?: string;
                /** @enum {string} */
                state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
                /** @enum {string} */
                type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
            }[];
            next_cursor?: string;
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.OperationStep__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_operations_id.serverProductOperationStep__": {
            items: {
                /** Format: date-time */
                created_at: string;
                detail: unknown;
                operation_id: string;
                phase: string;
                sequence: number;
                state: string;
            }[];
            next_cursor?: string;
        } | {
            items: {
                /** Format: date-time */
                created_at: string;
                operation_id: string;
                phase: string;
                sequence: number;
                state: string;
            }[];
            next_cursor?: string;
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ServerMediaOption__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverProductMediaOption__": {
            items: {
                image_id: string;
                image_name: string;
                revision: number;
                revision_id: string;
                /** Format: uint64-decimal */
                size_bytes: `${bigint}`;
            }[];
            next_cursor?: string;
        } | {
            items: {
                image_name: string;
                revision: number;
                revision_id: string;
                /** Format: uint64-decimal */
                size_bytes: `${bigint}`;
            }[];
            next_cursor?: string;
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ServerSummary__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_httpresource.ServerProductSummary__": {
            items: {
                access?: {
                    actions?: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
                    delegation_id?: string;
                    group_id?: string;
                    group_name?: string;
                    kind: string;
                    membership_id?: string;
                }[];
                allocation?: {
                    bandwidth?: {
                        /** Format: uint64-decimal */
                        egress_bps: `${bigint}`;
                        /** Format: uint64-decimal */
                        ingress_bps: `${bigint}`;
                    };
                    /** Format: uint64-decimal */
                    disk_bytes?: `${bigint}`;
                    /** Format: uint64-decimal */
                    memory_bytes?: `${bigint}`;
                    vcpus?: number;
                };
                availability_zone_name: string;
                host_id?: number;
                host_name?: string;
                installation_pending: boolean;
                metrics?: {
                    cpu_basis_points: number;
                    disk_read_bytes_per_second: number;
                    disk_read_operations_per_second: number;
                    /** Format: uint64-decimal */
                    disk_used_bytes: `${bigint}`;
                    disk_write_bytes_per_second: number;
                    disk_write_operations_per_second: number;
                    /** Format: uint64-decimal */
                    memory_used_bytes: `${bigint}`;
                    rx_bits_per_second: number;
                    tx_bits_per_second: number;
                };
                /** Format: date-time */
                metrics_at?: string;
                owner_id: string;
                owner_name: string;
                plan_revision_id: string;
                /** @enum {string} */
                power_state: "paused" | "running" | "stopped" | "unknown";
                primary_ip?: string;
                provider_id?: string;
                provider_name?: string;
                /** @enum {string} */
                provider_profile?: "native_qemu" | "pve" | "virtfusion";
                server: {
                    /** @enum {string} */
                    administrative_state: "enabled" | "held";
                    availability_zone_id: string;
                    /** Format: date-time */
                    created_at: string;
                    /** @enum {string} */
                    created_at_source: "administrator_confirmed" | "platform" | "trusted_import";
                    /** Format: date-time */
                    deleted_at?: string;
                    destructive_lock: boolean;
                    id: string;
                    /** @enum {string} */
                    kind: "native_qemu" | "pve_lxc" | "pve_qemu";
                    /** @enum {string} */
                    lifecycle: "active" | "deleted" | "destroying" | "error" | "provisioning";
                    name: string;
                    number: number;
                    suspended: boolean;
                    tombstone_reason?: string;
                    /** Format: date-time */
                    updated_at: string;
                };
                stale: boolean;
                traffic?: {
                    /** Format: uint64-decimal */
                    counted_bytes: `${bigint}`;
                    /** Format: date-time */
                    ends_at: string;
                    /** Format: uint64-decimal */
                    included_bytes: `${bigint}`;
                };
            }[];
            next_cursor?: string;
        } | {
            items: {
                access?: {
                    actions?: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
                    delegation_id?: string;
                    group_id?: string;
                    group_name?: string;
                    kind: string;
                    membership_id?: string;
                }[];
                installation_pending: boolean;
                metrics?: {
                    cpu_basis_points: number;
                    disk_read_bytes_per_second: number;
                    disk_read_operations_per_second: number;
                    /** Format: uint64-decimal */
                    disk_used_bytes: `${bigint}`;
                    disk_write_bytes_per_second: number;
                    disk_write_operations_per_second: number;
                    /** Format: uint64-decimal */
                    memory_used_bytes: `${bigint}`;
                    rx_bits_per_second: number;
                    tx_bits_per_second: number;
                };
                /** Format: date-time */
                metrics_at?: string;
                owner_id: string;
                owner_name: string;
                /** @enum {string} */
                power_state: "paused" | "running" | "stopped" | "unknown";
                primary_ip?: string;
                server: {
                    /** Format: date-time */
                    created_at: string;
                    destructive_lock: boolean;
                    id: string;
                    name: string;
                    number: number;
                };
                stale: boolean;
            }[];
            next_cursor?: string;
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_backups.backupSummary__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_backups.serverProductBackupSummary__": {
            items: {
                base_backup_id?: string;
                binding_generation: number;
                chain_depth: number;
                chain_root_id: string;
                /** @enum {string} */
                consistency: "crash_consistent" | "guest_frozen";
                /** Format: date-time */
                created_at: string;
                digest?: string;
                /** @enum {string} */
                health: "corrupt" | "healthy" | "missing" | "pending";
                /** Format: date-time */
                health_checked_at?: string;
                id: string;
                /** @enum {string} */
                method: "full" | "incremental";
                operation_id: string;
                repository_id: string;
                server_id: string;
                /** Format: uint64-decimal */
                size_bytes: `${bigint}`;
                /** @enum {string} */
                state: "creating" | "deleting" | "failed" | "missing" | "ready";
                /** Format: date-time */
                verified_at?: string;
                volumes: {
                    bitmap?: string;
                    device_index: number;
                    digest: string;
                    format: string;
                    object_id: string;
                    role: string;
                    /** Format: uint64-decimal */
                    size_bytes: `${bigint}`;
                    storage: {
                        storage_location_id?: string;
                        storage_pool_id?: string;
                    };
                    volume_id: string;
                }[];
            }[];
            next_cursor?: string;
        } | {
            items: {
                /** @enum {string} */
                consistency: "crash_consistent" | "guest_frozen";
                /** Format: date-time */
                created_at: string;
                /** @enum {string} */
                health: "corrupt" | "healthy" | "missing" | "pending";
                /** Format: date-time */
                health_checked_at?: string;
                id: string;
                /** @enum {string} */
                method: "full" | "incremental";
                operation_id: string;
                /** Format: uint64-decimal */
                size_bytes: `${bigint}`;
                /** @enum {string} */
                state: "creating" | "deleting" | "failed" | "missing" | "ready";
                /** Format: date-time */
                verified_at?: string;
                volumes: {
                    device_index: number;
                    role: string;
                    /** Format: uint64-decimal */
                    size_bytes: `${bigint}`;
                }[];
            }[];
            next_cursor?: string;
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_usage.customerCycle__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.UsageCycle__": {
            items: {
                /** Format: uint64-decimal */
                counted_bytes: `${bigint}`;
                cycle_months: number;
                /** @enum {string} */
                direction: "both" | "egress" | "ingress";
                /** Format: uint64-decimal */
                egress_bytes: `${bigint}`;
                /** Format: date-time */
                ends_at: string;
                /** @enum {string} */
                enforcement: "disconnect" | "none" | "rate_limit";
                enforcement_rate_kbps: number;
                /** Format: date-time */
                finalized_at?: string;
                id: string;
                /** Format: uint64-decimal */
                included_bytes: `${bigint}`;
                /** Format: uint64-decimal */
                ingress_bytes: `${bigint}`;
                /** Format: uint64-decimal */
                overage_bytes: `${bigint}`;
                owner_id: string;
                owner_name: string;
                plan_name: string;
                /** Format: date-time */
                quota_applied_at?: string;
                /** Format: uint64-decimal */
                quota_counted_bytes: `${bigint}`;
                quota_enforced: boolean;
                /** Format: date-time */
                quota_observed_at?: string;
                quota_reached_thresholds: number[];
                /** Format: date-time */
                scheduled_end_at: string;
                server_id: string;
                server_name: string;
                /** Format: date-time */
                started_at: string;
                /** @enum {string} */
                state: "closing" | "finalized" | "open" | "ready";
                warning_thresholds_basis_points: number[];
            }[];
            next_cursor?: string;
        } | {
            items: {
                /** Format: uint64-decimal */
                counted_bytes: `${bigint}`;
                cycle_months: number;
                /** @enum {string} */
                direction: "both" | "egress" | "ingress";
                /** Format: uint64-decimal */
                egress_bytes: `${bigint}`;
                /** Format: date-time */
                ends_at: string;
                /** @enum {string} */
                enforcement: "disconnect" | "none" | "rate_limit";
                enforcement_rate_kbps: number;
                entitlement_id: string;
                /** Format: date-time */
                finalized_at?: string;
                id: string;
                /** Format: uint64-decimal */
                included_bytes: `${bigint}`;
                /** Format: uint64-decimal */
                ingress_bytes: `${bigint}`;
                /** Format: uint64-decimal */
                overage_bytes: `${bigint}`;
                owner_id: string;
                owner_name: string;
                plan_name: string;
                plan_revision_id: string;
                plan_revision_number: number;
                quota_active_sources: number;
                /** Format: date-time */
                quota_applied_at?: string;
                quota_binding_generation: number;
                /** Format: uint64-decimal */
                quota_counted_bytes: `${bigint}`;
                quota_enforced: boolean;
                quota_error_code?: string;
                /** Format: date-time */
                quota_observed_at?: string;
                quota_reached_thresholds: number[];
                /** Format: date-time */
                scheduled_end_at: string;
                server_id: string;
                server_name: string;
                /** Format: date-time */
                started_at: string;
                /** @enum {string} */
                state: "closing" | "finalized" | "open" | "ready";
                traffic_policy_host_name: string;
                traffic_policy_revision: number;
                warning_thresholds_basis_points: number[];
            }[];
            next_cursor?: string;
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_network_interfaces.serverNICView__github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_network_interfaces.serverProductNICView__": {
            allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
            items: {
                addresses: {
                    address: string;
                    id: string;
                    ipv4_block_allocation_id?: string;
                    /** @enum {string} */
                    lifecycle: "active" | "released" | "reserved";
                    reverse_dns_available: boolean;
                }[];
                allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
                bridge_name?: string;
                delegations: {
                    id: string;
                    /** @enum {string} */
                    lifecycle: "active" | "released" | "reserved";
                    prefix: string;
                }[];
                host_id?: number;
                ipv4_blocks: {
                    active_address_count: number;
                    id: string;
                    /** @enum {string} */
                    lifecycle: "active" | "released" | "reserved";
                    original_address_count: number;
                    requested_units: number;
                    units: {
                        active_address_count: number;
                        gateway: string;
                        prefix: string;
                    }[];
                }[];
                /** @enum {string} */
                network_kind: "management" | "private" | "public" | "transfer";
                network_name: string;
                nic: {
                    /** Format: date-time */
                    activated_at?: string;
                    /** Format: date-time */
                    created_at: string;
                    device_index: number;
                    firewall_enabled: boolean;
                    id: string;
                    /** @enum {string} */
                    lifecycle: "active" | "released" | "reserved";
                    mac: string;
                    network_id: string;
                };
                vlan_id?: number;
            }[];
        } | {
            allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
            items: {
                addresses: {
                    address: string;
                    id: string;
                    ipv4_block_allocation_id?: string;
                    /** @enum {string} */
                    lifecycle: "active" | "released" | "reserved";
                    reverse_dns_available: boolean;
                }[];
                allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
                delegations: {
                    id: string;
                    /** @enum {string} */
                    lifecycle: "active" | "released" | "reserved";
                    prefix: string;
                }[];
                ipv4_blocks: {
                    active_address_count: number;
                    id: string;
                    /** @enum {string} */
                    lifecycle: "active" | "released" | "reserved";
                    original_address_count: number;
                    requested_units: number;
                    units: {
                        active_address_count: number;
                        gateway: string;
                        prefix: string;
                    }[];
                }[];
                /** @enum {string} */
                network_kind: "management" | "private" | "public" | "transfer";
                network_name: string;
                nic: {
                    device_index: number;
                    id: string;
                    /** @enum {string} */
                    lifecycle: "active" | "released" | "reserved";
                    network_id?: string;
                };
            }[];
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_volumes.serverProductVolumeView__github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_volumes.serverVolumeView__": {
            allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
            items: {
                allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
                /** Format: date-time */
                created_at: string;
                device_index: number;
                id: string;
                /** @enum {string} */
                lifecycle: "active" | "deleted" | "detached" | "released" | "reserved" | "uncertain";
                /** Format: uint64-decimal */
                pending_size_bytes?: `${bigint}`;
                role: string;
                /** Format: uint64-decimal */
                size_bytes: `${bigint}`;
                /** Format: date-time */
                updated_at: string;
            }[];
        } | {
            allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
            items: {
                allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
                binding_generation: number;
                /** Format: date-time */
                created_at: string;
                delete_modes?: ("discard" | "logical")[];
                device_index: number;
                format: string;
                id: string;
                /** @enum {string} */
                lifecycle: "active" | "deleted" | "detached" | "released" | "reserved" | "uncertain";
                /** Format: uint64-decimal */
                pending_size_bytes?: `${bigint}`;
                role: string;
                /** Format: uint64-decimal */
                size_bytes: `${bigint}`;
                storage: {
                    storage_location_id?: string;
                    storage_pool_id?: string;
                };
                storage_name: string;
                /** Format: date-time */
                updated_at: string;
            }[];
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverMediaView__github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverProductMediaView__": {
            allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
            items: {
                allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
                assignment_id: string;
                copy_state: string;
                /** Format: date-time */
                created_at: string;
                image: {
                    /** Format: date-time */
                    created_at: string;
                    enabled: boolean;
                    id: string;
                    /** @enum {string} */
                    kind: "bootable" | "install_media";
                    /** @enum {string} */
                    lifecycle: "active" | "retired";
                    name: string;
                    name_conflict?: boolean;
                    subscription_id?: string;
                    subscription_name?: string;
                    /** Format: date-time */
                    updated_at: string;
                };
                image_revision: {
                    contract: {
                        /** @constant */
                        purpose: "install_media";
                    } | {
                        guest: {
                            architecture: string;
                            credential_user: string;
                            /** @enum {string} */
                            family: "linux" | "windows";
                            firmware: {
                                secure_boot: boolean;
                                tpm_model?: string;
                                tpm_version?: string;
                                type: string;
                            };
                            generalized: boolean;
                            guest_agent: boolean;
                            hyper_v_features?: string[];
                            initialization: {
                                data_source: string;
                                kind: string;
                            };
                            signed_virtio_drivers: boolean;
                        };
                        /** @constant */
                        purpose: "provisioning";
                    } | {
                        /** Format: date-time */
                        expires_at: string;
                        guest: {
                            architecture: string;
                            credential_user: string;
                            /** @enum {string} */
                            family: "linux" | "windows";
                            firmware: {
                                secure_boot: boolean;
                                tpm_model?: string;
                                tpm_version?: string;
                                type: string;
                            };
                            generalized: boolean;
                            guest_agent: boolean;
                            hyper_v_features?: string[];
                            initialization: {
                                data_source: string;
                                kind: string;
                            };
                            signed_virtio_drivers: boolean;
                        };
                        /** @constant */
                        purpose: "rescue";
                    };
                    /** Format: date-time */
                    created_at: string;
                    created_by: string;
                    digest: string;
                    format: string;
                    id: string;
                    image_id: string;
                    number: number;
                    /** Format: date-time */
                    retired_at?: string;
                    /** Format: uint64-decimal */
                    size_bytes: `${bigint}`;
                };
                /** Format: date-time */
                mounted_at?: string;
                slot: number;
                /** @enum {string} */
                state: "ejected" | "ejecting" | "failed" | "mounted" | "mounting" | "uncertain";
                storage: {
                    storage_location_id?: string;
                    storage_pool_id?: string;
                };
            }[];
        } | {
            allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
            items: {
                allowed_actions: ("backup.create" | "backup.delete" | "backup.plan.assign" | "backup.read" | "backup.restore" | "backup.schedule" | "server.addresses.read" | "server.configure" | "server.console" | "server.credential.read" | "server.destroy" | "server.destructive_lock" | "server.firewall" | "server.install" | "server.media.eject" | "server.media.mount" | "server.metrics.read" | "server.migrate" | "server.migrate.finish" | "server.nic.create" | "server.nic.delete" | "server.nic.readdress" | "server.nic.update" | "server.password_reset" | "server.power_off" | "server.read" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.reverse_dns" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.usage.read" | "server.volume.attach" | "server.volume.create" | "server.volume.delete" | "server.volume.detach" | "server.volume.grow")[];
                assignment_id: string;
                image_name: string;
                /** Format: date-time */
                mounted_at?: string;
                /** Format: uint64-decimal */
                size_bytes: `${bigint}`;
                slot: number;
                /** @enum {string} */
                state: "ejected" | "ejecting" | "failed" | "mounted" | "mounting" | "uncertain";
            }[];
        };
        "routing.Either_github.com_Ithildur_virtoka_internal_panel_store.NativeImportIntentResult_github.com_Ithildur_virtoka_internal_panel_store.PVEImportIntentResult_": {
            operation: {
                actor: {
                    id: string;
                    /** @enum {string} */
                    kind: "api_token" | "system" | "user";
                    /** @enum {string} */
                    role: "administrator" | "operator" | "support" | "user" | "viewer" | "";
                };
                attention?: string;
                binding_generation?: number;
                cancellation_allowed: boolean;
                /** Format: date-time */
                created_at: string;
                dispatch_count: number;
                error_code?: string;
                error_message?: string;
                /** Format: date-time */
                finished_at?: string;
                id: string;
                input: unknown;
                input_digest: string;
                phase: string;
                provider_task_ref?: string;
                resources: {
                    id: string;
                    /** @enum {string} */
                    kind: "authentication" | "availability_zone" | "backend" | "backup" | "backup_plan" | "backup_plan_revision" | "backup_repository" | "catalog_image" | "group" | "group_membership" | "host" | "host_network" | "image_revision" | "image_subscription" | "live_migration_session" | "maintenance" | "media_assignment" | "migration_retention" | "nic_policy" | "network" | "network_interface" | "object_endpoint" | "plan" | "plan_revision" | "provisioning_profile" | "profile_revision" | "provider" | "release" | "rescue_session" | "reverse_dns_provider" | "reverse_dns_record" | "server" | "server_delegation" | "storage_location" | "storage_pool" | "system_setting" | "usage_cycle" | "usage_ledger" | "user" | "volume";
                }[];
                retry_allowed: boolean;
                retry_of?: string;
                /** Format: date-time */
                started_at?: string;
                /** @enum {string} */
                state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
                /** @enum {string} */
                type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
            };
            reused: boolean;
            server: {
                /** @enum {string} */
                administrative_state: "enabled" | "held";
                availability_zone_id: string;
                /** Format: date-time */
                created_at: string;
                /** @enum {string} */
                created_at_source: "administrator_confirmed" | "platform" | "trusted_import";
                /** Format: date-time */
                deleted_at?: string;
                destructive_lock: boolean;
                id: string;
                /** @enum {string} */
                kind: "native_qemu" | "pve_lxc" | "pve_qemu";
                /** @enum {string} */
                lifecycle: "active" | "deleted" | "destroying" | "error" | "provisioning";
                name: string;
                number: number;
                suspended: boolean;
                tombstone_reason?: string;
                /** Format: date-time */
                updated_at: string;
            };
        } | {
            operation: {
                actor: {
                    id: string;
                    /** @enum {string} */
                    kind: "api_token" | "system" | "user";
                    /** @enum {string} */
                    role: "administrator" | "operator" | "support" | "user" | "viewer" | "";
                };
                attention?: string;
                binding_generation?: number;
                cancellation_allowed: boolean;
                /** Format: date-time */
                created_at: string;
                dispatch_count: number;
                error_code?: string;
                error_message?: string;
                /** Format: date-time */
                finished_at?: string;
                id: string;
                input: unknown;
                input_digest: string;
                phase: string;
                provider_task_ref?: string;
                resources: {
                    id: string;
                    /** @enum {string} */
                    kind: "authentication" | "availability_zone" | "backend" | "backup" | "backup_plan" | "backup_plan_revision" | "backup_repository" | "catalog_image" | "group" | "group_membership" | "host" | "host_network" | "image_revision" | "image_subscription" | "live_migration_session" | "maintenance" | "media_assignment" | "migration_retention" | "nic_policy" | "network" | "network_interface" | "object_endpoint" | "plan" | "plan_revision" | "provisioning_profile" | "profile_revision" | "provider" | "release" | "rescue_session" | "reverse_dns_provider" | "reverse_dns_record" | "server" | "server_delegation" | "storage_location" | "storage_pool" | "system_setting" | "usage_cycle" | "usage_ledger" | "user" | "volume";
                }[];
                retry_allowed: boolean;
                retry_of?: string;
                /** Format: date-time */
                started_at?: string;
                /** @enum {string} */
                state: "cancel_requested" | "cancelled" | "failed" | "queued" | "running" | "succeeded" | "uncertain";
                /** @enum {string} */
                type: "backup.create" | "backup.delete" | "backup.restore" | "backup.verify" | "host.identity.rotate" | "host.nic_policy.apply" | "host.network.apply" | "host.remove" | "host.workspace.cleanup" | "image.delete" | "image.import" | "release.update" | "server.configure" | "server.destroy" | "server.unlock" | "server.import" | "server.media.eject" | "server.media.mount" | "server.migrate" | "server.migrate.finish" | "server.migrate.resolve" | "server.nic.change" | "server.normalize" | "server.password_reset" | "server.power_off" | "server.preallocate" | "server.provision" | "server.rebind" | "server.reboot" | "server.reinstall" | "server.rescue.enter" | "server.rescue.exit" | "server.shutdown" | "server.start" | "server.suspend" | "server.unsuspend" | "server.volume.change" | "server.volume.grow" | "usage.finalize";
            };
            reused: boolean;
            server: {
                /** @enum {string} */
                administrative_state: "enabled" | "held";
                availability_zone_id: string;
                /** Format: date-time */
                created_at: string;
                /** @enum {string} */
                created_at_source: "administrator_confirmed" | "platform" | "trusted_import";
                /** Format: date-time */
                deleted_at?: string;
                destructive_lock: boolean;
                id: string;
                /** @enum {string} */
                kind: "native_qemu" | "pve_lxc" | "pve_qemu";
                /** @enum {string} */
                lifecycle: "active" | "deleted" | "destroying" | "error" | "provisioning";
                name: string;
                number: number;
                suspended: boolean;
                tombstone_reason?: string;
                /** Format: date-time */
                updated_at: string;
            };
        };
        "server_batches.listBatchReinstallImagesView": {
            items: components["schemas"]["store.InstallImageOption"][];
        };
        "server_notices.serverNoticesView": {
            servers: {
                [key: string]: components["schemas"]["domain.Maintenance"][];
            };
        };
        "servers.preallocationRequest": {
            host_id: number;
            name: string;
            networks: components["schemas"]["domain.NetworkAttachmentSpec"][];
            owner_id: string;
            plan_revision_id: string;
            server_kind: components["schemas"]["domain.ServerKind"];
            storage_location_id?: string;
            storage_pool_id?: string;
        };
        "servers.preallocationResponse": {
            server: components["schemas"]["domain.Server"];
        };
        "servers.provisionServerRequest": {
            host_id: number;
            image_id: string;
            name: string;
            networks: components["schemas"]["domain.NetworkAttachmentSpec"][];
            owner_id: string;
            plan_revision_id: string;
            server_kind: components["schemas"]["domain.ServerKind"];
            ssh_key_ids?: string[];
            storage_location_id?: string;
            storage_pool_id?: string;
            timezone?: string;
        };
        "storage_locations.createStorageLocationView": {
            reused: boolean;
            storage_location: components["schemas"]["domain.StorageLocation"];
        };
        "store.BackupPlanRevisionOption": {
            id: string;
            number: number;
            plan_id: string;
            plan_name: string;
            policy: components["schemas"]["domain.BackupPolicy"];
        };
        "store.DashboardSummary": {
            active_operations: number;
            attention_operations: number;
            current_counted_bytes: components["schemas"]["domain.Bytes"];
            current_egress_bytes: components["schemas"]["domain.Bytes"];
            current_included_bytes: components["schemas"]["domain.Bytes"];
            current_ingress_bytes: components["schemas"]["domain.Bytes"];
            current_usage_cycles: number;
            hosts: number;
            maintenance_hosts: number;
            pending_hosts: number;
            running_servers: number;
            servers: number;
            unhealthy_hosts: number;
        };
        "store.EmergencyNetworkBlockResult": {
            block: components["schemas"]["domain.EmergencyNetworkBlock"];
            operations: components["schemas"]["domain.Operation"][];
        };
        "store.EmergencyNetworkBlockView": {
            approval_required: boolean;
            /** Format: date-time */
            approved_at?: string;
            approved_by?: components["schemas"]["domain.PrincipalRef"];
            /** Format: date-time */
            created_at: string;
            created_by: components["schemas"]["domain.PrincipalRef"];
            deny: components["schemas"]["domain.NICDenyRule"][];
            enforcement?: components["schemas"]["domain.EmergencyNetworkHostEnforcement"][];
            /** Format: date-time */
            expires_at: string;
            id: string;
            reason: string;
            /** Format: date-time */
            revoked_at?: string;
            revoked_by?: components["schemas"]["domain.PrincipalRef"];
            scope: components["schemas"]["domain.EmergencyNetworkScope"];
            scope_id?: string;
            state: components["schemas"]["domain.EmergencyNetworkBlockState"];
        };
        "store.FirewallPolicyAssignResult": {
            assignment: components["schemas"]["domain.FirewallPolicyAssignment"];
            operations: components["schemas"]["domain.Operation"][];
        };
        "store.FirewallPolicyRolloutResult": {
            assignment_count: number;
            assignments?: components["schemas"]["domain.FirewallPolicyAssignment"][];
            host_count: number;
            operations?: components["schemas"]["domain.Operation"][];
            revision_id: string;
            rollout_id: string;
        };
        "store.HostCapacityChange": {
            expected_revision: number;
            limits: components["schemas"]["domain.HostCapacityLimits"];
        };
        "store.HostKSMChange": {
            expected_revision: number;
            override?: boolean;
        };
        "store.HostNetworkConfiguration": {
            applying: boolean;
            configuration: components["schemas"]["domain.NetworkConfiguration"];
            operation_id?: string;
            pending?: components["schemas"]["domain.NetworkConfigurationChange"];
            revision: number;
        };
        "store.HostNetworkInterface": {
            active: boolean;
            addresses: string[];
            kind: string;
            members: string[];
            name: string;
            vlan_aware: boolean;
        };
        "store.HostNetworkMapping": {
            bridge: string;
            kind: components["schemas"]["domain.NetworkKind"];
            name: string;
            network_id: string;
            topology: components["schemas"]["domain.NetworkTopology"];
            vlan_id?: number;
        };
        "store.HostNetworkOption": {
            active: boolean;
            kind: string;
            name: string;
            provider_kind: components["schemas"]["domain.ProviderKind"];
            target: components["schemas"]["domain.NetworkHostTarget"];
            vlan_aware: boolean;
        };
        "store.HostRemovalBlocker": {
            count: number;
            kind: string;
            operations?: components["schemas"]["store.HostRemovalOperation"][];
            resource_ids: string[];
        };
        "store.HostRemovalOperation": {
            id: string;
            state: components["schemas"]["domain.OperationState"];
            type: components["schemas"]["domain.OperationType"];
        };
        "store.HostSettingsChange": {
            capacity?: components["schemas"]["store.HostCapacityChange"];
            ksm?: components["schemas"]["store.HostKSMChange"];
            timezone?: components["schemas"]["store.HostTimezoneChange"];
            virtualization?: components["schemas"]["store.HostVirtualizationChange"];
        };
        "store.HostStorageOption": {
            active: boolean;
            available_bytes: components["schemas"]["domain.Bytes"];
            backend_identity: string;
            capacity_bytes: components["schemas"]["domain.Bytes"];
            content: string[];
            enabled: boolean;
            mount_identity: string;
            name: string;
            observed_at: string;
            provider_kind: components["schemas"]["domain.ProviderKind"];
            shared: boolean;
            storage_kind: string;
            used_bytes: components["schemas"]["domain.Bytes"];
        };
        "store.HostTimezoneChange": {
            expected: string;
            value: string;
        };
        "store.HostVirtualization": {
            capacity?: components["schemas"]["domain.HostCapacity"];
            native?: components["schemas"]["store.NativeHostFacts"];
            profile: components["schemas"]["domain.NodeProfile"];
            pve?: components["schemas"]["store.PVEHostFacts"];
        };
        "store.HostVirtualizationChange": {
            expected_revision: number;
            overrides: components["schemas"]["domain.HostVirtualizationOverrides"];
        };
        "store.ImageSubscription": {
            base_url: string;
            /** Format: date-time */
            checked_at?: string;
            enabled: boolean;
            id: string;
            name: string;
            sequence: number;
            sync_failed: boolean;
            /** Format: date-time */
            synced_at?: string;
        };
        "store.InstallImageOption": {
            id: string;
            name: string;
            os_family: components["schemas"]["domain.GuestOSFamily"];
            ssh_key_supported: boolean;
            timezone_supported: boolean;
        };
        "store.InstallNetworkOption": {
            allocation_mode?: string;
            delegated_prefix_length?: number;
            id: string;
            ipv4_prefixes: components["schemas"]["store.InstallOption"][];
            ipv6_delegation_prefixes: components["schemas"]["store.InstallOption"][];
            ipv6_prefixes: components["schemas"]["store.InstallOption"][];
            name: string;
            prefix_length?: number;
        };
        "store.InstallOption": {
            allocation_mode?: string;
            delegated_prefix_length?: number;
            id: string;
            name: string;
            prefix_length?: number;
        };
        "store.InstallResources": {
            default_timezone: string;
            networks: components["schemas"]["store.InstallNetworkOption"][];
            storages: components["schemas"]["store.InstallOption"][];
        };
        "store.IPGroupNetwork": {
            id: string;
            name: string;
        };
        "store.IPGroupSummary": {
            address_assignment_mode: components["schemas"]["domain.AddressAssignmentMode"];
            allocated_ipv4_24_units?: number;
            allocation_mode: components["schemas"]["domain.IPAllocationMode"];
            assigned_address_count: number;
            availability_zone_id: string;
            available_delegated_prefix_count?: string;
            available_ipv4_24_units?: number;
            /** Format: date-time */
            created_at: string;
            delegated_prefix_capacity?: string;
            delegated_prefix_count: number;
            delegated_prefix_length?: number;
            family: number;
            gateway: string;
            id: string;
            network_id: string;
            network_name: string;
            networks: components["schemas"]["store.IPGroupNetwork"][];
            prefix: string;
            provider_id: string;
            provider_kind: components["schemas"]["domain.ProviderKind"];
            range_count: number;
            reservation_count: number;
            total_ipv4_24_units?: number;
        };
        "store.MFAStatus": {
            enabled: boolean;
            /** Format: date-time */
            enabled_at?: string;
            remaining_recovery_codes: number;
        };
        "store.NativeHostFacts": {
            cgroup_v2: boolean;
            cpu_model: string;
            host_cpu: components["schemas"]["domain.NativeHostCPU"];
            host_identity: string;
            kvm_available: boolean;
            libvirt_version: string;
            machines: components["schemas"]["domain.NativeMachineCapability"][];
            migration: components["schemas"]["domain.NativeMigrationCapability"];
            /** Format: date-time */
            network_observed_at?: string;
            /** Format: date-time */
            observed_at: string;
            operating_system: components["schemas"]["domain.NativeHostOS"];
            privileged_qemu: boolean;
            qemu_user?: string;
            qemu_user_verified: boolean;
            qemu_version: string;
            security_driver: string;
            time_synchronized: boolean;
        };
        "store.NetworkConfigurationEdit": {
            base_revision: string;
            change: components["schemas"]["domain.InterfaceChange"];
            expected_revision: number;
        };
        "store.NetworkDetail": {
            bindings: components["schemas"]["domain.NetworkHostBinding"][];
            network: components["schemas"]["domain.Network"];
            prefixes: components["schemas"]["domain.NetworkPrefix"][];
        };
        "store.NetworkSummary": {
            capabilities: components["schemas"]["domain.NetworkCapabilities"];
            counts_toward_allowance: boolean;
            /** Format: date-time */
            created_at: string;
            dns: string[];
            id: string;
            kind: components["schemas"]["domain.NetworkKind"];
            lifecycle: components["schemas"]["domain.ResourceLifecycle"];
            name: string;
            provider_id: string;
            provider_kind: components["schemas"]["domain.ProviderKind"];
            provider_name: string;
            reverse_dns_provider_id?: string;
            topology: components["schemas"]["domain.NetworkTopology"];
            /** Format: date-time */
            updated_at: string;
            vlan_id?: number;
        };
        "store.NICFirewallApplyResult": {
            firewall: components["schemas"]["domain.NICFirewallRules"];
            operation: components["schemas"]["domain.Operation"];
        };
        "store.PlanRevisionOption": {
            id: string;
            networks: components["schemas"]["domain.NICEntitlement"][];
            number: number;
            plan_id: string;
            plan_name: string;
            resources: components["schemas"]["domain.ResourceLimits"];
        };
        "store.ProfileCreationDefaults": {
            cpu_type?: string;
            guest_agent: boolean;
            hardware?: components["schemas"]["domain.QEMUHardwarePolicy"];
            native_machine?: components["schemas"]["store.ProfileMachineDefault"];
            network_queues?: number;
            on_boot: boolean;
        };
        "store.ProfileHostOption": {
            id: number;
            name: string;
        };
        "store.ProfileImageOption": {
            name: string;
            revision: components["schemas"]["domain.ImageRevision"];
        };
        "store.ProfileMachineDefault": {
            architecture: string;
            machine: string;
        };
        "store.ProfileNetworkOption": {
            detail: components["schemas"]["store.NetworkDetail"];
            host_ids: number[];
        };
        "store.ProfileResourceOptions": {
            cpu_types?: string[];
            defaults: components["schemas"]["store.ProfileCreationDefaults"];
            hosts: components["schemas"]["store.ProfileHostOption"][];
            images: components["schemas"]["store.ProfileImageOption"][];
            native_machines?: components["schemas"]["domain.NativeMachineCapability"][];
            networks: components["schemas"]["store.ProfileNetworkOption"][];
            provider: components["schemas"]["domain.Provider"];
            storage: components["schemas"]["store.ProfileStorageOption"];
        };
        "store.ProfileRevisionOption": {
            id: string;
            number: number;
            os_family: components["schemas"]["domain.GuestOSFamily"];
            profile_id: string;
            profile_name: string;
            provider_id: string;
            provider_kind: components["schemas"]["domain.ProviderKind"];
            provider_name: string;
            resources: components["schemas"]["domain.ResourceLimits"];
            server_kind: components["schemas"]["domain.ServerKind"];
        };
        "store.ProfileStorageOption": {
            host_id?: number;
            host_name: string;
            name: string;
            provider_kind: components["schemas"]["domain.ProviderKind"];
            qualification?: components["schemas"]["domain.StorageQualification"];
            shared: boolean;
            storage: components["schemas"]["domain.StorageRef"];
        };
        "store.ProvisioningIntentResult": {
            operation: components["schemas"]["domain.Operation"];
            reused: boolean;
            server: components["schemas"]["domain.Server"];
        };
        "store.PVEHostFacts": {
            cpu_model: string;
            cpu_types: string[];
            /** Format: date-time */
            network_observed_at?: string;
            node_name: string;
            nodes: components["schemas"]["nodeproto.PVEClusterNode"][];
            /** Format: date-time */
            observed_at: string;
            version: string;
        };
        "store.ReinstallImages": {
            default_timezone: string;
            items: components["schemas"]["store.InstallImageOption"][];
        };
        "store.RetainedBackup": {
            /** Format: date-time */
            created_at: string;
            health: components["schemas"]["domain.BackupHealth"];
            id: string;
            operation_id: string;
            repository_name: string;
            server_id: string;
            server_name: string;
            size_bytes: components["schemas"]["domain.Bytes"];
            state: components["schemas"]["domain.BackupState"];
        };
        "store.ServerOption": {
            id: string;
            kind: components["schemas"]["domain.ServerKind"];
            name: string;
            owner_id: string;
            owner_name: string;
        };
        "store.ServerPlanChangeOptions": {
            current_resources: components["schemas"]["domain.ResourceLimits"];
            items: components["schemas"]["store.PlanRevisionOption"][];
        };
        "store.UserOption": {
            email: string;
            first_name: string;
            id: string;
            last_name: string;
        };
        /** Format: binary */
        "system.appearanceImage": string;
        "system.appearanceView": {
            accent_rgb: number[];
            favicon_url: string;
            logo_url: string;
            revision: number;
            site_name: string;
            timezone: string;
        };
        "system.panelUpdateNodeState": {
            attempt_count: number;
            current: boolean;
            id: number;
            last_error?: string;
            name: string;
            update_state?: string;
            version: string;
        };
        "system.panelUpdateView": {
            bundled_node_version: string;
            channel: string;
            discovery_error?: string;
            installed_digest: string;
            job: components["schemas"]["update.Status"];
            latest_version?: string;
            nodes: components["schemas"]["system.panelUpdateNodeState"][];
            panel_version: string;
            update_available: boolean;
        };
        "system.recoverPanelUpdateView": {
            job: components["schemas"]["update.Status"];
        };
        "system.releaseTrustRotationInput": {
            public_key_pem: string;
            signature: string;
        };
        "system.releaseTrustRotationResult": {
            fingerprint: string;
            sequence: number;
        };
        "system.retryNodeUpdateView": {
            node: components["schemas"]["release.UpdateHost"];
        };
        "system.rotateCredentialKeyView": {
            key_version: number;
        };
        "system.settingsView": {
            settings: components["schemas"]["domain.SystemSetting"][];
        };
        "system.settingUpdate": {
            expected_revision: number;
            value: unknown;
        };
        "system.startPanelUpdateView": {
            job: components["schemas"]["update.Status"];
        };
        "system.updateSettingView": {
            reused: boolean;
            setting: components["schemas"]["domain.SystemSetting"];
        };
        "system.virtualizationSettingsUpdate": {
            ksm?: components["schemas"]["system.settingUpdate"];
            virtualization?: components["schemas"]["system.settingUpdate"];
        };
        "system.virtualizationSettingsView": {
            ksm?: components["schemas"]["domain.SystemSetting"];
            reused: boolean;
            virtualization?: components["schemas"]["domain.SystemSetting"];
        };
        "update.QueueInput": {
            channel: string;
            expected_current_version: string;
            target_version: string;
        };
        "update.Status": {
            candidate_digest?: string;
            channel?: string;
            error?: string;
            expected_current_version?: string;
            /** Format: date-time */
            finished_at?: string;
            id?: string;
            log_tail?: string;
            phase?: string;
            /** Format: date-time */
            started_at?: string;
            state: string;
            target_version?: string;
            update_id?: string;
        };
        "usage.exportUsageCycleView": {
            adjustments: components["schemas"]["domain.UsageAdjustment"][];
            cycle: components["schemas"]["domain.UsageCycle"];
            line_items: components["schemas"]["domain.UsageLineItem"][];
            schema_version: number;
        };
        "usage.exportUsageEvidenceView": {
            evidence: components["schemas"]["domain.UsageCycleEvidence"];
            schema_version: number;
        };
        "users.changeUsersLifecycleView": {
            reused: boolean;
            users: components["schemas"]["domain.User"][];
        };
        "users.createUserView": {
            reused: boolean;
            user: components["schemas"]["domain.User"];
        };
        "vf.address": {
            address: string;
        };
        "vf.createServerRequest": {
            cpuCores?: string;
            hypervisorId: string;
            ipv4?: string;
            memory?: string;
            networkProfile?: string;
            networkSpeedInbound?: string;
            networkSpeedOutbound?: string;
            packageId: string;
            serviceRef: string;
            storage?: string;
            storageProfile?: string;
            traffic?: string;
            userId: string;
        };
        "vf.createUser": {
            email: string;
            extRelationId?: string;
            name: string;
            relStr?: string;
        };
        "vf.credential": {
            email: string;
            password: string;
        };
        "vf.data_github.com_Ithildur_virtoka_internal_panel_api_vf.credential_": {
            data: components["schemas"]["vf.credential"];
        };
        "vf.data_github.com_Ithildur_virtoka_internal_panel_api_vf.loginResponse_": {
            data: components["schemas"]["vf.loginResponse"];
        };
        "vf.data_github.com_Ithildur_virtoka_internal_panel_api_vf.serverView_": {
            data: components["schemas"]["vf.serverView"];
        };
        "vf.data_github.com_Ithildur_virtoka_internal_panel_api_vf.userView_": {
            data: components["schemas"]["vf.userView"];
        };
        "vf.loginResponse": {
            authentication: {
                endpoint: string;
                endpoint_complete: string;
                expiry: {
                    /** Format: date-time */
                    expires: string;
                    ttl: number;
                };
                tokens: {
                    [key: string]: string;
                };
            };
        };
        "vf.message": {
            msg: string;
        };
        "vf.networkInterface": {
            ipv4: components["schemas"]["vf.address"][];
            ipv6: components["schemas"]["vf.subnet"][];
        };
        "vf.packageChange": {
            info: string[];
        };
        "vf.serverView": {
            /** Format: date-time */
            created: string;
            hostname: string | null;
            hypervisorId: number;
            id: number;
            name: string;
            network: {
                interfaces: components["schemas"]["vf.networkInterface"][];
            };
            ownerId: number;
            settings: {
                resources: {
                    cpuCores: number;
                    memory: number;
                    storage: number;
                    traffic: number;
                };
            };
            suspended: boolean;
        };
        "vf.subnet": {
            cidr: number;
            subnet: string;
        };
        "vf.throttled": {
            errors: string[];
            retry_after_seconds?: number;
        };
        "vf.userView": {
            admin: boolean;
            /** Format: date-time */
            created: string;
            email: string;
            extRelationId: number | null;
            id: number;
            name: string;
            password?: string;
            relStr?: string;
            selfService: number;
            suspended: boolean;
            twoFactorAuth: boolean;
            /** Format: date-time */
            updated: string;
        };
        "vf.validation": {
            errors: string[];
        };
        "volumes.attachServerVolumeInput": Record<string, never>;
        "volumes.volumeCreateInput": {
            size_bytes: components["schemas"]["domain.Bytes"];
            storage: components["schemas"]["domain.StorageRef"];
        };
        "volumes.volumeDeleteInput": {
            mode: components["schemas"]["domain.VolumeDeleteMode"];
        };
        "volumes.volumeGrowthInput": {
            requested_size: components["schemas"]["domain.Bytes"];
        };
    };
    responses: never;
    parameters: never;
    requestBodies: never;
    headers: never;
    pathItems: never;
}
export type $defs = Record<string, never>;
export interface operations {
    post_api_v1_auth_login: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["auth.loginRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.loginView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_auth_logout: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_auth_mfa_enrollment: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["auth.mfaEnrollmentStartRequest"];
            };
        };
        responses: {
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.MFAEnrollmentStartResult"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_auth_mfa_enrollment_confirm: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["auth.mfaEnrollmentConfirmRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.MFAEnrollmentConfirmResult"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_auth_notifications: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.MailPreference"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_auth_notifications: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.MailPreferenceChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.MailPreferenceChangeView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_auth_password: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["auth.passwordChangeRequest"];
            };
        };
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_auth_profile: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.accountProfileView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_auth_profile: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["auth.accountProfileChangeRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.changeAccountProfileView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_auth_session: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.sessionView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_auth_session: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.renewSessionView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_auth_session_impersonate: {
        parameters: {
            query?: never;
            header: {
                "X-Virtoka-Impersonate-User": string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.sessionView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_auth_session_verify: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["auth.sessionVerifyRequest"];
            };
        };
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_auth_ssh_keys: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.listOwnSSHKeysView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_auth_ssh_keys: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["auth.userSSHKeyInput"];
            };
        };
        responses: {
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.createOwnSSHKeyView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_auth_ssh_keys_keyID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                keyID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_auth_tokens: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.APIToken_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_auth_tokens: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["auth.apiTokenRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.APITokenResult"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["auth.APITokenResult"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_auth_tokens_tokenID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                tokenID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_availability_zones: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                match?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.AvailabilityZone_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_availability_zones: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.AvailabilityZoneCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["availability_zones.createAvailabilityZoneView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["availability_zones.createAvailabilityZoneView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_availability_zones_zoneID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                zoneID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.AvailabilityZoneRename"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.renameAvailabilityZoneView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_backend_inventory_inventoryID_import: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                inventoryID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.pveImportRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_store.NativeImportIntentResult_github.com_Ithildur_virtoka_internal_panel_store.PVEImportIntentResult_"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_store.NativeImportIntentResult_github.com_Ithildur_virtoka_internal_panel_store.PVEImportIntentResult_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_backend_inventory_inventoryID_import_preview: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                inventoryID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_control.NativeImportPreview_github.com_Ithildur_virtoka_internal_panel_control.PVEImportPreview_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_backup_plan_revisions_revisionID_retire: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                revisionID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.RetireRevision"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.retireBackupPlanRevisionView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_backup_plans: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                match?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.BackupPlan_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_backup_plans: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.BackupPlanCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["backup_plans.createBackupPlanView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["backup_plans.createBackupPlanView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_backup_plans_planID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                planID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.BackupPlan"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_backup_plans_planID_draft: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                planID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.BackupPlanDraft"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_backup_plans_planID_draft: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                planID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.BackupPlanDraftUpdate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.updateBackupPlanDraftView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_backup_plans_planID_publish: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                planID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.PublishDraft"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishBackupPlanView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishBackupPlanView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_backup_plans_planID_revisions: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                planID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.BackupPlanRevision_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_backup_repositories: {
        parameters: {
            query?: {
                cursor?: string;
                host_id?: string;
                limit?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.BackupRepositoryView_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_backup_repositories: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.BackupRepositoryCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["backup_repositories.createBackupRepositoryView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["backup_repositories.createBackupRepositoryView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_backup_repositories_repositoryID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                repositoryID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.BackupRepositoryView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_backup_repositories_repositoryID_revisions: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                repositoryID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.BackupRepositoryRevision_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_backup_repositories_repositoryID_revisions: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                repositoryID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.BackupRepositoryRevisionCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishBackupRepositoryRevisionView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishBackupRepositoryRevisionView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_backups_retained: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_store.RetainedBackup_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_catalog_image_batches_delete: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["catalog_image_batches.catalogImageBatchDeleteRequest"];
            };
        };
        responses: {
            /** @description Multi-Status */
            207: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["catalog_image_batches.deleteCatalogImageBatchView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_catalog_images: {
        parameters: {
            query?: {
                cursor?: string;
                kind?: string;
                lifecycle?: string;
                limit?: string;
                match?: string;
                purpose?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.CatalogImage_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_catalog_images: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.CatalogImageCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["catalog_images.createCatalogImageView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["catalog_images.createCatalogImageView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_catalog_images_imageID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                imageID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.CatalogImage"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_catalog_images_imageID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                imageID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.deleteCatalogImageView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_catalog_images_imageID_enabled: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                imageID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.changeCatalogImageEnabledInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeCatalogImageEnabledView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_catalog_images_imageID_imports: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                imageID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ImageImportCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.importCatalogImageView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.importCatalogImageView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_catalog_images_imageID_revisions: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                imageID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ImageRevision_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_catalog_images_imageID_revisions_revisionID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                imageID: string;
                revisionID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.ImageRevision"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_console_consoleID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                consoleID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Binary WebSocket relay. Requires a session, exact HTTPS Origin and the single-use console ticket cookie; see api.md. */
            101: {
                headers: {
                    Connection: string;
                    Upgrade: string;
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_dashboard: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.DashboardSummary"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_firewall_policies: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.FirewallPolicyView_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_firewall_policies: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.FirewallPolicyCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["firewall_policies.createFirewallPolicyView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["firewall_policies.createFirewallPolicyView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_firewall_policies_policyID_revisions: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                policyID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.FirewallPolicyRevision_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_firewall_policies_policyID_revisions: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                policyID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.FirewallPolicyRevisionPublish"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishFirewallPolicyRevisionView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishFirewallPolicyRevisionView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_firewall_policies_policyID_revisions_revisionID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                policyID: string;
                revisionID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.FirewallPolicyRevision"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_firewall_policies_policyID_revisions_revisionID_rollout_impact: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                policyID: string;
                revisionID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.FirewallPolicyImpact"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_firewall_policies_policyID_revisions_revisionID_rollouts: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                policyID: string;
                revisionID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.FirewallPolicyRollout"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.rolloutFirewallPolicyRevisionView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.rolloutFirewallPolicyRevisionView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_firewall_policy_assignments_scope_scopeID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                scope: string;
                scopeID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.getFirewallPolicyAssignmentView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_firewall_policy_assignments_scope_scopeID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                scope: string;
                scopeID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.FirewallPolicyAssign"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.assignFirewallPolicyView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_firewall_policy_assignments_scope_scopeID_rules: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                scope: string;
                scopeID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.NICFirewallRules"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_firewall_policy_assignments_scope_scopeID_rules: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                scope: string;
                scopeID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.NICFirewallApply"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.NICFirewallApplyResult"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_group_invitations: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.GroupInvitation_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_group_invitations_invitationID_response: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                invitationID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.GroupInvitationRespond"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.respondGroupInvitationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_groups: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                match?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.Group_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_groups: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.GroupCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["groups.createGroupView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["groups.createGroupView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_groups_groupID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                groupID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.groupDetail"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_groups_groupID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                groupID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.GroupRename"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.renameGroupView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_groups_groupID_close: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                groupID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.GroupClose"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.closeGroupView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_groups_groupID_delegations: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                server_id?: string;
            };
            header?: never;
            path: {
                groupID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.GroupDelegation_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_groups_groupID_invitations: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                groupID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.GroupInvitation_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_groups_groupID_invitations: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                groupID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.GroupInvitationCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.createGroupInvitationView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.createGroupInvitationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_groups_groupID_invitations_invitationID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                groupID: string;
                invitationID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.GroupInvitationRevoke"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.revokeGroupInvitationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_groups_groupID_memberships: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                groupID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.GroupMember_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_groups_groupID_memberships_userID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                groupID: string;
                userID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.GroupMembershipRemove"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.removeGroupMembershipView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_groups_groupID_memberships_userID_role: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                groupID: string;
                userID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.GroupMembershipRoleChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeGroupMembershipRoleView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_groups_groupID_owner_restore: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                groupID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.GroupOwnerRestore"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.restoreGroupOwnerView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_groups_groupID_servers_serverID_delegations: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                groupID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ServerDelegationChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeServerDelegationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_host_batches_action: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                action: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostBatchActionRequest"];
            };
        };
        responses: {
            /** @description Multi-Status */
            207: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.submitHostBatchActionView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts: {
        parameters: {
            query?: {
                availability_zone_id?: string;
                cursor?: string;
                limit?: string;
                match?: string;
                provider_id?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_httpresource.HostSummary_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.HostCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["hosts.createHostView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["hosts.createHostView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Host"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_hosts_hostID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.HostRename"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.renameHostView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_hosts_hostID_availability_zone: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.AvailabilityZoneChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeAvailabilityZoneView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_hosts_hostID_capacity_policy: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostCapacityPolicyRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Host"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_control_identity_repairs: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostEnrollmentCredential"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.repairHostControlIdentityView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_default_revisions: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.HostDefaultPublish"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishHostDefaultView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishHostDefaultView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_default_revisions_current: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.HostDefaultState"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_hosts_hostID_enabled: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.changeHostEnabledInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeHostEnabledView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_hosts_hostID_enrollment: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostEnrollmentChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeHostEndpointView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_enrollment_host_key_confirm: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostKeyConfirmation"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.confirmHostKeyView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_enrollment_host_key_probe: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.probeHostKeyView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_enrollment_install: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostEnrollmentCredential"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.enrollHostView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_health: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.HostHealth"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_identity_rotations: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Operation"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_inventory: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.BackendInventory_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_hosts_hostID_ksm_policy: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostKSMPolicyRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Host"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_hosts_hostID_maintenance: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostMaintenanceRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Host"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_hosts_hostID_management_endpoint: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostEndpointChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeHostEndpointView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_manual_package: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["enrollment.PairingOptions"];
            };
        };
        responses: {
            /** @description Download */
            200: {
                headers: {
                    /** @description Attachment filename. */
                    "Content-Disposition": string;
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/gzip": components["schemas"]["routing.binary"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_meter: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.HostMeterStatus"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_meter_history: {
        parameters: {
            query?: {
                after?: string;
                from?: string;
                limit?: string;
                source_id?: string;
                through?: string;
            };
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["nodeproto.MeterHistoryListResponse"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_meter_integrity_events_eventID_resolve: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                eventID: string;
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.MeterAuditResolution"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.resolveMeterAuditView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_metrics: {
        parameters: {
            query: {
                from: string;
                /** @description Maximum point count, 1–2000; defaults to 1000. */
                max_points?: number;
                resolution: components["schemas"]["domain.MetricResolution"];
                to: string;
            };
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.MetricSeries"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_network_configuration: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.HostNetworkConfiguration"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_hosts_hostID_network_configuration: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["store.NetworkConfigurationEdit"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.HostNetworkConfiguration"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_hosts_hostID_network_configuration: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.NetworkConfigurationRevision"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.HostNetworkConfiguration"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_network_configuration_apply: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.NetworkConfigurationRevision"];
            };
        };
        responses: {
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Operation"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_network_interfaces: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.hostNetworkInterfacesView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_network_mappings: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.hostNetworkMappingsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_pairing: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.getNodePairingView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_pairing: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["enrollment.PairingOptions"];
            };
        };
        responses: {
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.startNodePairingView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_hosts_hostID_pairing: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_refresh: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostRefreshRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.HostHealth"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_removal_blockers: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.getHostRemovalBlockersView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_remove: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.removeHostRequest"];
            };
        };
        responses: {
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Operation"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_resource_options: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.listHostResourceOptionsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_hosts_hostID_settings: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["store.HostSettingsChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Host"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_hosts_hostID_storage_location_probes: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["nodeproto.NativeStorageProbeRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["nodeproto.NativeStorageProbeResponse"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_hosts_hostID_traffic_policy: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostTrafficPolicyRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Host"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_hostID_virtualization: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.HostVirtualization"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_hosts_hostID_virtualization_defaults: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.hostVirtualizationDefaultsRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Host"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_hosts_settings: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["hosts.getHostSettingsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_image_copy_batches_delete: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["image_copy_batches.imageCopiesDeleteRequest"];
            };
        };
        responses: {
            /** @description Multi-Status */
            207: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["image_copy_batches.deleteCatalogImageCopyBatchView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_image_revisions_revisionID_copies: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                revisionID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.imageCopiesCreateRequest"];
            };
        };
        responses: {
            /** @description Multi-Status */
            207: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.createCatalogImageCopiesView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_image_revisions_revisionID_copy_targets: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                revisionID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.listCatalogImageCopyTargetsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_image_subscriptions: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["image_subscriptions.subscriptionsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_image_subscriptions: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["imagecatalog.ImportRequest"];
            };
        };
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_image_subscriptions_subscriptionID_enabled: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                subscriptionID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["image_subscriptions.enabledInput"];
            };
        };
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_image_subscriptions_subscriptionID_sync: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                subscriptionID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_ip_groups: {
        parameters: {
            query?: {
                availability_zone_id?: string;
                cursor?: string;
                family?: string;
                limit?: string;
                match?: string;
                provider_id?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_store.IPGroupSummary_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_ip_groups_ipGroupID_assignment_mode: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                ipGroupID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.IPGroupAddressAssignmentModeChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeIPGroupAddressAssignmentModeView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_ip_groups_ipGroupID_availability_zone: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                ipGroupID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.IPGroupAvailabilityZoneChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeIPGroupAvailabilityZoneView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_network_policies_baseline: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["network_policies.getNetworkPolicyBaselineView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_networks: {
        parameters: {
            query?: {
                cursor?: string;
                host_id?: string;
                limit?: string;
                provider_id?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_store.NetworkSummary_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_networks: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.NetworkCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["networks.createNetworkView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["networks.createNetworkView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_networks_networkID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                networkID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.NetworkDetail"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_networks_networkID_delegation_prefixes: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                networkID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.NetworkDelegationCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.addNetworkDelegationView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.addNetworkDelegationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_networks_networkID_host_bindings_hostID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                hostID: string;
                networkID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.bindNetworkHostInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.networkHostBindingView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_networks_networkID_host_bindings_hostID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                hostID: string;
                networkID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.networkHostBindingView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_networks_networkID_prefixes: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                networkID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.NetworkPrefixCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.addNetworkPrefixView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.addNetworkPrefixView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_networks_networkID_prefixes_prefixID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                networkID: string;
                prefixID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.NetworkPrefix"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_networks_networkID_prefixes_prefixID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                networkID: string;
                prefixID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.NetworkPrefix"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_networks_networkID_prefixes_prefixID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                networkID: string;
                prefixID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["control.NetworkPrefixDeleted"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_networks_networkID_prefixes_prefixID_ranges: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                networkID: string;
                prefixID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.NetworkIPRangeCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.addNetworkIPRangeView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.addNetworkIPRangeView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_networks_networkID_prefixes_prefixID_reservations: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                networkID: string;
                prefixID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.NetworkIPReservationCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.reserveNetworkIPRangeView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.reserveNetworkIPRangeView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_networks_networkID_prefixes_prefixID_reservations_reservationID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                networkID: string;
                prefixID: string;
                reservationID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.releaseNetworkIPReservationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_networks_emergency_blocks: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_store.EmergencyNetworkBlockView_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_networks_emergency_blocks: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.EmergencyNetworkBlockCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["networks.createEmergencyNetworkBlockView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["networks.createEmergencyNetworkBlockView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_networks_emergency_blocks_blockID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                blockID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.EmergencyNetworkBlockView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_networks_emergency_blocks_blockID_approval: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                blockID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.EmergencyNetworkBlockDecision"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["networks.createEmergencyNetworkBlockView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_networks_emergency_blocks_blockID_revocation: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                blockID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.EmergencyNetworkBlockDecision"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["networks.createEmergencyNetworkBlockView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_node_pairing_completion: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["nodepair.Completion"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["node_pairing.completeNodePairingView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_node_pairing_identity: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["nodepair.IdentityRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["nodepair.Identity"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_notices: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                state?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.Maintenance_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_notices: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["domain.MaintenanceSpec"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["notices.createNoticeView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["notices.createNoticeView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_notices_noticeID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                noticeID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.getNoticeView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_notices_noticeID_action: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                action: string;
                noticeID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.MaintenanceChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeNoticeView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_notices_noticeID_audience: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                noticeID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.noticeAudienceView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_notices_noticeID_deliveries: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                noticeID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.MaintenanceDelivery_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_notices_noticeID_revisions: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                noticeID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.MaintenanceRevision_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_notices_inbox: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.Maintenance_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_notices_preview: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["domain.MaintenanceSpec"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["notices.previewNoticeView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_notifications_email: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.MailSettings"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_notifications_email: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.MailSettingsChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["notifications.setMailSettingsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_notifications_email_templates: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["notifications.listMailTemplatesView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_notifications_email_templates_eventKind_locale: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                eventKind: string;
                locale: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.MailTemplateChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["notifications.setMailTemplateView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_notifications_email_templates_eventKind_locale: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                eventKind: string;
                locale: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["notifications.resetMailTemplateView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_notifications_webhooks: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.WebhookEndpoint"][];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_notifications_webhooks: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.WebhookCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["notifications.createWebhookView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["notifications.createWebhookView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_notifications_webhooks_webhookID_state: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                webhookID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.WebhookState"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["notifications.setWebhookStateView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_object_endpoints: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ObjectEndpointView_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_object_endpoints: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ObjectEndpointCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["object_endpoints.createObjectEndpointView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["object_endpoints.createObjectEndpointView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_object_endpoints_endpointID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                endpointID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.ObjectEndpointView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_object_endpoints_endpointID_revisions: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                endpointID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ObjectEndpointRevision_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_object_endpoints_endpointID_revisions: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                endpointID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ObjectEndpointRevisionCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishObjectEndpointRevisionView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishObjectEndpointRevisionView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_operations: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                match?: string;
                needs_attention?: string;
                q?: string;
                server_id?: string;
                state_group?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.Operation__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_httpresource.ServerProductOperation__"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_operations_operationID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                operationID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_operations_operationID_cancel: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                operationID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": Record<string, never>;
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationView"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_operations_operationID_execution: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                operationID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["nodeproto.OperationInspection"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_operations_operationID_resolve_deletion: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                operationID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.resolveDeletionInput"];
            };
        };
        responses: {
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_operations_operationID_resolve_migration: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                operationID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.migrationResolutionInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_operations_operationID_resolve_not_executed: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                operationID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": Record<string, never>;
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_operations_operationID_retain_volume: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                operationID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.retainVolumeInput"];
            };
        };
        responses: {
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_operations_operationID_retry: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                operationID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": Record<string, never>;
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_operations_operationID_review: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                operationID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": Record<string, never>;
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Operation"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_operations_operationID_secret_claims: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                operationID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.claimOperationSecretInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.claimOperationSecretView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_operations_operationID_steps: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                operationID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.OperationStep__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_operations_id.serverProductOperationStep__"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_options_backup_plan_revisions: {
        parameters: {
            query?: {
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["options.listBackupPlanRevisionOptionsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_options_install_images: {
        parameters: {
            query?: {
                host_id?: string;
                plan_revision_id?: string;
                server_kind?: string;
                storage_id?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["options.installImagesResponse"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_options_install_resources: {
        parameters: {
            query?: {
                host_id?: string;
                server_kind?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.InstallResources"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_options_plan_revisions: {
        parameters: {
            query?: {
                availability_zone_id?: string;
                memory_bytes?: string;
                nics?: string;
                q?: string;
                storage_bytes?: string;
                vcpus?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["options.listPlanRevisionOptionsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_options_profile_resources: {
        parameters: {
            query?: {
                selected_image_revision_id?: string;
                server_kind?: string;
                storage_location_id?: string;
                storage_pool_id?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.ProfileResourceOptions"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_options_profile_revisions: {
        parameters: {
            query?: {
                availability_zone_id?: string;
                host_id?: string;
                provider_id?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["options.listProfileRevisionOptionsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_options_profile_storages: {
        parameters: {
            query?: {
                q?: string;
                storage_location_id?: string;
                storage_pool_id?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["options.listProfileStorageOptionsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_options_servers: {
        parameters: {
            query?: {
                exclude_owner_id?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["options.listServerOptionsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_options_users: {
        parameters: {
            query?: {
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["options.listUserOptionsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_options_users_userID_ssh_keys: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                userID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["options.listUserSSHKeyOptionsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_plan_revisions_revisionID_retire: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                revisionID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.RetireRevision"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.retirePlanRevisionView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_plans: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                match?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.Plan_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_plans: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.PlanCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["plans.createPlanView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["plans.createPlanView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_plans_planID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                planID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Plan"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_plans_planID_draft: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                planID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.PlanDraft"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_plans_planID_draft: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                planID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.PlanDraftUpdate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.updatePlanDraftView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_plans_planID_publish: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                planID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.PublishDraft"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishPlanView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishPlanView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_plans_planID_revisions: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                planID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.PlanRevision_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_provisioning_profile_revisions_revisionID_retire: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                revisionID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.RetireRevision"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.retireProfileRevisionView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_provisioning_profiles: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                match?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ProvisioningProfile_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_provisioning_profiles: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ProfileCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["provisioning_profiles.createProfileView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["provisioning_profiles.createProfileView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_provisioning_profiles_profileID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                profileID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.ProvisioningProfile"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_provisioning_profiles_profileID_draft: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                profileID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.ProvisioningProfileDraft"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_provisioning_profiles_profileID_draft: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                profileID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ProfileDraftUpdate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.updateProfileDraftView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_provisioning_profiles_profileID_publish: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                profileID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.PublishDraft"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishProfileView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.publishProfileView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_provisioning_profiles_profileID_revisions: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                profileID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ProvisioningProfileRevision_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_queue_events: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                match?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.QueueEvent_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_remote_console_assignmentID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                assignmentID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Reusable Native VNC binary WebSocket relay. Backend VNC password authentication; no Panel session cookie. Controlled by remote_vnc_enabled. */
            101: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_reverse_dns_providers: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["reverse_dns_providers.listReverseDNSProvidersView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_reverse_dns_providers: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ReverseDNSProviderCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["reverse_dns_providers.createReverseDNSProviderView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["reverse_dns_providers.createReverseDNSProviderView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_reverse_dns_requests: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ReverseDNSRecord_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_reverse_dns_requests_requestID_retry: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                requestID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["reverse_dns.retryReverseDNSInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["reverse_dns.retryReverseDNSView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_reverse_dns_requests_requestID_reviews: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                requestID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ReverseDNSReview"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["reverse_dns.reviewReverseDNSView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_server_batches_action: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                action: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.serverBatchActionRequest"];
            };
        };
        responses: {
            /** @description Multi-Status */
            207: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_server_batches_id.submitServerBatchActionProductView_github.com_Ithildur_virtoka_internal_panel_api_v1_server_batches_id.submitServerBatchActionView_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_server_batches_reinstall_images: {
        parameters: {
            query: {
                server_id: string[];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["server_batches.listBatchReinstallImagesView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_server_delegations_delegationID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                delegationID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ServerDelegationRevoke"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.revokeServerDelegationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_server_notices: {
        parameters: {
            query: {
                server_id: string[];
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["server_notices.serverNoticesView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers: {
        parameters: {
            query?: {
                availability_zone_id?: string;
                cursor?: string;
                host_id?: string;
                limit?: string;
                match?: string;
                owner_id?: string;
                provider_id?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ServerSummary__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_httpresource.ServerProductSummary__"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["servers.provisionServerRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.ProvisioningIntentResult"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.ProvisioningIntentResult"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverDetail_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverProductDetail_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_actions_action: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                action: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.reinstallActionInput_github.com_Ithildur_virtoka_internal_panel_routing.Either_github.com_Ithildur_virtoka_internal_domain.EnterRescueIntent_github.com_Ithildur_virtoka_internal_panel_routing.Either_github.com_Ithildur_virtoka_internal_domain.MigrateServerIntent_struct______"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.submitServerActionView_github.com_Ithildur_virtoka_internal_panel_httpresource.OperationSubmission_"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.submitServerActionView_github.com_Ithildur_virtoka_internal_panel_httpresource.OperationSubmission_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_actions_install: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["domain.InstallServerIntent"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.installResponse"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.installResponse"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_addresses: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.getServerAddressesView_github.com_Ithildur_virtoka_internal_nodeproto.ServerAddressesResponse_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_servers_serverID_administrative_state: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ServerStateChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeServerStateView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_assignment_changes: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.OwnerChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.transferServerOwnerView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.transferServerOwnerView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_audit: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.AuditEvent_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_backup_plan: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.getServerBackupPlanView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_servers_serverID_backup_plan: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ServerBackupPlanChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.assignServerBackupPlanView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_backup_repositories: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.backupRepositorySummary_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_backup_schedule: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_domain.ServerBackupSchedule_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverProductBackupSchedule_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_servers_serverID_backup_schedule: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ServerBackupScheduleChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.changeServerBackupScheduleProductView_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.changeServerBackupScheduleView_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_backups: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_backups.backupSummary__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_backups.serverProductBackupSummary__"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_backups: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["backups.backupCreateInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_servers_serverID_backups_backupID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                backupID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["backups.deleteServerBackupInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_backups_backupID_restore: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                backupID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["backups.backupRestoreInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_backups_backupID_restore_plan: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                backupID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["control.BackupRestorePlan"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_configuration: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.ServerConfiguration"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_configuration_changes: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["domain.ServerConfigurationChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeServerConfigurationView"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeServerConfigurationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_configuration_plans: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.configurationPlanInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.ServerConfigurationPlan"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_console_tickets: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.consoleTicketResponse"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_credential_reveals: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.revealServerCredentialView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_servers_serverID_destructive_lock: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ServerDestructiveLockChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.changeServerDestructiveLockView_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.changeServerStateView_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_hardware_changes: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.hardwareChangesView_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.customerHardwareChange__github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.hardwareChangesView_github.com_Ithildur_virtoka_internal_domain.HardwareChange__"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_servers_serverID_hardware_changes_changeID: {
        parameters: {
            query?: {
                field?: string;
            };
            header?: never;
            path: {
                changeID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_install_images: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.installImagesResponse"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_media: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverMediaView__github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverProductMediaView__"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_media_mounts: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.mediaMountInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_media_options: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ServerMediaOption__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.serverProductMediaOption__"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_media_assignmentID_eject: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                assignmentID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.ejectServerMediaInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_metrics: {
        parameters: {
            query: {
                from: string;
                /** @description Maximum point count, 1–2000; defaults to 1000. */
                max_points?: number;
                resolution: components["schemas"]["domain.MetricResolution"];
                to: string;
            };
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.MetricSeries"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_migration_completions: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": Record<string, never>;
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.finishServerMigrationView"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.finishServerMigrationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_native_config_rollout_plan: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["control.NativeConfigRolloutPlan"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_native_config_rollouts: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.nativeConfigRolloutInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.rolloutNativeConfigView"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.rolloutNativeConfigView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_native_config_state: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.NativeConfigState"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_servers_serverID_native_config_tracking: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.NativeConfigTrackingChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeNativeConfigTrackingView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_network_interfaces: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_network_interfaces.serverNICView__github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_network_interfaces.serverProductNICView__"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_network_interfaces: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["network_interfaces.nicCreateInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_servers_serverID_network_interfaces_nicID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                nicID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_servers_serverID_network_interfaces_nicID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                nicID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["network_interfaces.nicUpdateInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_network_interfaces_nicID_address_reassignments: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                nicID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["network_interfaces.nicReaddressInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_network_interfaces_nicID_addresses: {
        parameters: {
            query?: {
                cursor?: string;
                ipv4_block_allocation_id?: string;
                limit?: string;
                query?: string;
            };
            header?: never;
            path: {
                nicID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_network_interfaces.serverNICAddress_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_servers_serverID_network_interfaces_nicID_addresses_assignmentID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                assignmentID: string;
                nicID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_network_interfaces_nicID_firewall_status: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                nicID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.NICFirewallStatus"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_servers_serverID_network_interfaces_nicID_ipv4_blocks_allocationID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                allocationID: string;
                nicID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: {
            content: {
                "application/json": components["schemas"]["network_interfaces.deleteServerNICIPv4BlockInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_network_interfaces_nicID_tenant_firewall: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                nicID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.NICFirewallRules"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_servers_serverID_network_interfaces_nicID_tenant_firewall: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                nicID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.TenantFirewallApply"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["network_interfaces.tenantFirewallApplyView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_network_options: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ServerNetworkOption_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_normalization_plans: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["domain.NativeNormalizationSelection"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.NativeNormalizationPlan"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_normalization_plans_planID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                planID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.NativeNormalizationPlan"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_normalization_plans_planID_execution: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                planID: string;
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.nativeNormalizationExecutionInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.executeNativeNormalizationView"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.executeNativeNormalizationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_password_resets: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.passwordResetInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.resetServerPasswordView"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.resetServerPasswordView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_plan_change_options: {
        parameters: {
            query?: {
                q?: string;
            };
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.ServerPlanChangeOptions"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_plan_changes: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.PlanChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changePlanView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changePlanView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_servers_serverID_preallocation: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.Server"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_pve_lock: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["control.PVEGuestLock"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_rebinds: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["id.serverRebindInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.rebindServerView"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.rebindServerView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_reinstall_images: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.ReinstallImages"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_remote_console: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["control.RemoteConsoleAccess"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_rescue_images: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.RescueImageOption_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_reverse_dns: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.listServerReverseDNSProductView_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.listServerReverseDNSView_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_reverse_dns: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.ReverseDNSRequestCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.requestServerReverseDNSProductView_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.requestServerReverseDNSView_"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.requestServerReverseDNSProductView_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id.requestServerReverseDNSView_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_serial_console_tickets: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.consoleTicketResponse"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_ssh_key_options: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.listServerSSHKeyOptionsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_storage_options: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.ServerStorageOption_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_unlock: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["domain.UnlockServerIntent"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.unlockPVEGuestView"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.unlockPVEGuestView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_servers_serverID_volumes: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_volumes.serverProductVolumeView__github.com_Ithildur_virtoka_internal_panel_httpresource.ResourcePage_github.com_Ithildur_virtoka_internal_panel_api_v1_servers_id_volumes.serverVolumeView__"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_volumes: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["volumes.volumeCreateInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_servers_serverID_volumes_volumeID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
                volumeID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["volumes.volumeDeleteInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    delete_api_v1_servers_serverID_volumes_volumeID_attachment: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
                volumeID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_volumes_volumeID_attachments: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
                volumeID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["volumes.attachServerVolumeInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_serverID_volumes_volumeID_growths: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                serverID: string;
                volumeID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["volumes.volumeGrowthInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.OperationSubmission"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_servers_preallocations: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["servers.preallocationRequest"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["servers.preallocationResponse"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["servers.preallocationResponse"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_storage_locations: {
        parameters: {
            query?: {
                cursor?: string;
                host_id?: string;
                limit?: string;
                provider_id?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.StorageLocation_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_storage_locations: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.StorageLocationCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["storage_locations.createStorageLocationView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["storage_locations.createStorageLocationView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_storage_pools: {
        parameters: {
            query?: {
                cursor?: string;
                host_id?: string;
                limit?: string;
                provider_id?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.StoragePool_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_system_appearance: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["system.appearanceView"];
                };
            };
            /** @description Not Modified */
            304: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_system_appearance_asset: {
        parameters: {
            query?: {
                hash?: string;
            };
            header?: never;
            path: {
                asset: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Site logo or browser icon. */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "image/jpeg": components["schemas"]["system.appearanceImage"];
                    "image/png": components["schemas"]["system.appearanceImage"];
                };
            };
            /** @description Not Modified */
            304: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_system_audit: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                match?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.AuditEvent_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_system_credential_key_rotations: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["system.rotateCredentialKeyView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_system_release_trust_rotations: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["system.releaseTrustRotationInput"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["system.releaseTrustRotationResult"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_system_settings: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["system.settingsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_system_settings_key: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                key: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["system.settingUpdate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["system.updateSettingView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_system_status: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.PlatformStatus"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_system_update: {
        parameters: {
            query?: {
                channel?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["system.panelUpdateView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_system_update: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["update.QueueInput"];
            };
        };
        responses: {
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["system.startPanelUpdateView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_system_update_nodes_hostID_retry: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                hostID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["system.retryNodeUpdateView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_system_update_recover: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Accepted */
            202: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["system.recoverPanelUpdateView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_system_virtualization_settings: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["system.virtualizationSettingsUpdate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["system.virtualizationSettingsView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_usage_cycles: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                match?: string;
                q?: string;
                server_id?: string;
                state?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_panel_api_v1_usage.customerCycle__github.com_Ithildur_virtoka_internal_panel_httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.UsageCycle__"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_usage_cycles_cycleID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                cycleID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["routing.Either_github.com_Ithildur_virtoka_internal_panel_api_v1_usage.usageCycleView_github.com_Ithildur_virtoka_internal_domain.UsageCycleDetail_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_usage_cycles_cycleID_evidence: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                cycleID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.UsageCycleEvidence"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_usage_cycles_cycleID_evidence_export: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                cycleID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["usage.exportUsageEvidenceView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_usage_cycles_cycleID_export: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                cycleID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["usage.exportUsageCycleView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_usage_hosts: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                match?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.HostUsageSummary_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_users: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
                match?: string;
                q?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.User_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_users: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.UserCreate"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["users.createUserView"];
                };
            };
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["users.createUserView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_users_userID: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                userID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.User"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    patch_api_v1_users_userID: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                userID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.UserProfileChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeUserProfileView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_users_userID_groups: {
        parameters: {
            query?: {
                cursor?: string;
                limit?: string;
            };
            header?: never;
            path: {
                userID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpboundary.HTTPPage_github.com_Ithildur_virtoka_internal_domain.Group_"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_users_userID_lifecycle: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                userID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.UserLifecycleChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeUserLifecycleView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_users_userID_mfa: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                userID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["store.MFAStatus"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_users_userID_mfa_recovery_codes: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                userID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.replaceUserRecoveryCodesView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_api_v1_users_userID_notifications: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                userID: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["domain.MailPreference"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    put_api_v1_users_userID_notifications: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                userID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.MailPreferenceChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["httpresource.MailPreferenceChangeView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_users_userID_password_reset: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                userID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.UserPasswordReset"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.resetUserPasswordView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_users_userID_role: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path: {
                userID: string;
            };
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.UserRoleChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["id.changeUserRoleView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_v1_users_batch_lifecycle: {
        parameters: {
            query?: never;
            header?: {
                "Idempotency-Key"?: string;
            };
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["control.UserLifecycleBatchChange"];
            };
        };
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["users.changeUsersLifecycleView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    post_api_vf_v1_servers: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["vf.createServerRequest"];
            };
        };
        responses: {
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.data_github.com_Ithildur_virtoka_internal_panel_api_vf.serverView_"];
                };
            };
            /** @description Unauthorized */
            401: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Forbidden */
            403: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Not Found */
            404: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Unprocessable Entity */
            422: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description Too Many Requests */
            429: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.throttled"];
                };
            };
            /** @description VirtFusion API error */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
        };
    };
    get_api_vf_v1_servers_id: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.data_github.com_Ithildur_virtoka_internal_panel_api_vf.serverView_"];
                };
            };
            /** @description Unauthorized */
            401: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Forbidden */
            403: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Not Found */
            404: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Unprocessable Entity */
            422: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description Too Many Requests */
            429: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.throttled"];
                };
            };
            /** @description VirtFusion API error */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
        };
    };
    delete_api_vf_v1_servers_id: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Unauthorized */
            401: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Forbidden */
            403: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Not Found */
            404: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Unprocessable Entity */
            422: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description Locked */
            423: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Too Many Requests */
            429: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.throttled"];
                };
            };
            /** @description VirtFusion API error */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
        };
    };
    put_api_vf_v1_servers_id_package_package: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: string;
                package: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.packageChange"];
                };
            };
            /** @description Unauthorized */
            401: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Forbidden */
            403: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Not Found */
            404: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Unprocessable Entity */
            422: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description Locked */
            423: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description Too Many Requests */
            429: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.throttled"];
                };
            };
            /** @description VirtFusion API error */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
        };
    };
    post_api_vf_v1_servers_id_suspend: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Unauthorized */
            401: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Forbidden */
            403: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Not Found */
            404: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Conflict */
            409: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Unprocessable Entity */
            422: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description Locked */
            423: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Too Many Requests */
            429: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.throttled"];
                };
            };
            /** @description VirtFusion API error */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
        };
    };
    post_api_vf_v1_servers_id_unsuspend: {
        parameters: {
            query?: never;
            header?: never;
            path: {
                id: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description No Content */
            204: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Unauthorized */
            401: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Forbidden */
            403: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Not Found */
            404: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Conflict */
            409: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Unprocessable Entity */
            422: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description Locked */
            423: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Too Many Requests */
            429: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.throttled"];
                };
            };
            /** @description VirtFusion API error */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
        };
    };
    get_api_vf_v1_token_authenticate_: {
        parameters: {
            query?: {
                1?: string;
                2?: string;
            };
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description See Other */
            303: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Unauthorized */
            401: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Forbidden */
            403: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Not Found */
            404: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Unprocessable Entity */
            422: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description VirtFusion API error */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
        };
    };
    post_api_vf_v1_users: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody: {
            content: {
                "application/json": components["schemas"]["vf.createUser"];
            };
        };
        responses: {
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.data_github.com_Ithildur_virtoka_internal_panel_api_vf.userView_"];
                };
            };
            /** @description Unauthorized */
            401: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Forbidden */
            403: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Not Found */
            404: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Unprocessable Entity */
            422: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description Too Many Requests */
            429: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.throttled"];
                };
            };
            /** @description VirtFusion API error */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
        };
    };
    get_api_vf_v1_users_ref_byExtRelation: {
        parameters: {
            query?: {
                relStr?: string;
            };
            header?: never;
            path: {
                ref: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.data_github.com_Ithildur_virtoka_internal_panel_api_vf.userView_"];
                };
            };
            /** @description Unauthorized */
            401: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Forbidden */
            403: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Not Found */
            404: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Unprocessable Entity */
            422: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description Too Many Requests */
            429: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.throttled"];
                };
            };
            /** @description VirtFusion API error */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
        };
    };
    post_api_vf_v1_users_ref_byExtRelation_resetPassword: {
        parameters: {
            query?: {
                relStr?: string;
            };
            header?: never;
            path: {
                ref: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description Created */
            201: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.data_github.com_Ithildur_virtoka_internal_panel_api_vf.credential_"];
                };
            };
            /** @description Unauthorized */
            401: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Forbidden */
            403: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Not Found */
            404: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Unprocessable Entity */
            422: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description Too Many Requests */
            429: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.throttled"];
                };
            };
            /** @description VirtFusion API error */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
        };
    };
    post_api_vf_v1_users_ref_serverAuthenticationTokens_id: {
        parameters: {
            query?: {
                relStr?: string;
            };
            header?: never;
            path: {
                id: string;
                ref: string;
            };
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.data_github.com_Ithildur_virtoka_internal_panel_api_vf.loginResponse_"];
                };
            };
            /** @description Unauthorized */
            401: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content?: never;
            };
            /** @description Forbidden */
            403: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Not Found */
            404: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
            /** @description Unprocessable Entity */
            422: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.validation"];
                };
            };
            /** @description Too Many Requests */
            429: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.throttled"];
                };
            };
            /** @description VirtFusion API error */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["vf.message"];
                };
            };
        };
    };
    get_health_live: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["health.liveView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
    get_health_ready: {
        parameters: {
            query?: never;
            header?: never;
            path?: never;
            cookie?: never;
        };
        requestBody?: never;
        responses: {
            /** @description OK */
            200: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["health.readyView"];
                };
            };
            /** @description Request failed; see error.code and error.request_id. */
            default: {
                headers: {
                    /** @description Request correlation identifier. */
                    "X-Request-ID": string;
                    [name: string]: unknown;
                };
                content: {
                    "application/json": components["schemas"]["HTTPErrorEnvelope"];
                };
            };
        };
    };
}
