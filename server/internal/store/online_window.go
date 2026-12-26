package store

import (
	"fmt"
	"time"
)

// onlineWindow is how long after its last authenticated sign of life a device counts as
// online, on every platform: agents report every 15 minutes, so one interval plus slack.
// Shorter would show healthy devices offline and, as the floor of the tenant's offline
// threshold (alerts, system health), alert on them.
const onlineWindow = 20 * time.Minute

// onlineWindowSQL is onlineWindow for queries that derive the state in SQL.
var onlineWindowSQL = fmt.Sprintf("interval '%d seconds'", int(onlineWindow/time.Second))
