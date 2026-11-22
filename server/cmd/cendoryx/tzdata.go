// Windows has no IANA zone database (Linux reads /usr/share/zoneinfo): the setup wizard and
// site time zones (Asia/Jakarta) need it embedded, or time.LoadLocation fails (pilot Task 8).
package main

import _ "time/tzdata"
