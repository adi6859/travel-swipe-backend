package safety

import (
	"fmt"
	"strconv"
)

// NotBlockedSQL is a predicate that holds when neither the viewer (a bind
// parameter such as "$1") nor otherCol (a column) has blocked the other.
// Every query that returns people to people must include it.
func NotBlockedSQL(viewerArg, otherCol string) string {
	return fmt.Sprintf(`NOT EXISTS (
		SELECT 1 FROM user_blocks ub
		WHERE (ub.blocker_id = %[1]s AND ub.blocked_id = %[2]s)
		   OR (ub.blocker_id = %[2]s AND ub.blocked_id = %[1]s))`, viewerArg, otherCol)
}

// MatchingPausedSQL is a predicate that holds while userCol has open reports
// from at least three distinct reporters filed in the seven days before
// nowArg. Resolving the reports lifts the pause; nothing is stored. Only
// reports on the user count: reports on things they own (crews) go to the
// moderation queue alone.
func MatchingPausedSQL(userCol, nowArg string) string {
	return fmt.Sprintf(`(SELECT count(DISTINCT r.reporter_id) FROM user_reports r
		WHERE r.target_user_id = %s AND r.target_type = 'user' AND r.status = 'open'
		  AND r.created_at > %s::timestamptz - interval '%s') >= %s`,
		userCol, nowArg, pauseWindowSQL, strconv.Itoa(pauseReporters))
}
