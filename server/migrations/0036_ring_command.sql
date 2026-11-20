-- Ring command (vision §5 "bunyikan alarm"): the agent sounds the alarm at full volume
-- for a fixed time so a misplaced handset can be found. It carries no payload, which the
-- existing payload-shape check already enforces through its ELSE branch ({}).
ALTER TABLE command DROP CONSTRAINT IF EXISTS command_type_check;
ALTER TABLE command ADD CONSTRAINT command_type_check
    CHECK (command_type IN ('lock', 'reboot', 'ring', 'message', 'wipe', 'install_app', 'uninstall_app', 'push_file'));
