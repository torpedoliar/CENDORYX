package store

import "time"

// A device is online while its last heartbeat is inside its platform's window. The Windows
// agent reports every 15 minutes (agent-windows/main.go), so its window is one interval plus
// slack; the other platforms report far more often and keep five minutes. Queries that use
// onlineWindowSQL alias the device table as d.
const onlineWindowSQL = `(CASE WHEN d.platform = 'windows' THEN interval '20 minutes' ELSE interval '5 minutes' END)`

// windowsOfflineFloor applies the same Windows window to the tenant's configurable offline
// threshold (alerts, system health): a shorter setting would flag every healthy PC.
const windowsOfflineFloor = 20 * time.Minute
