// Package safety owns blocks, reports and admin moderation. Its SQL helpers
// are the single block and pause rule every people query must apply.
package safety

import (
	stdErrors "errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrUserNotFound   = stdErrors.New("safety: user not found")
	ErrReportNotFound = stdErrors.New("safety: report not found")
	ErrReportResolved = stdErrors.New("safety: report already resolved")
	errTargetNotFound = stdErrors.New("safety: report target not found")
)

const (
	maxBlocks            = 2000
	maxBlockReasonLen    = 200
	maxReportDetailsLen  = 1000
	maxResolveNoteLen    = 500
	maxSuspendReasonLen  = 500
	reportsPerDay        = 20
	reportWindow         = 24 * time.Hour
	pauseReporters       = 3
	pauseWindowSQL       = "7 days"
	defaultBlocksLimit   = 20
	maxBlocksLimit       = 50
	defaultReportsLimit  = 50
	maxReportsLimit      = 200
	TargetTypeUser       = "user"
	TargetTypeCrew       = "crew"
	ReportStatusOpen     = "open"
	ReportStatusActioned = "actioned"
	ReportStatusDismiss  = "dismissed"
	ResolveDismiss       = "dismiss"
	ResolveSuspendUser   = "suspend_user"
)

var reportReasons = map[string]bool{
	"spam": true, "harassment": true, "inappropriate_content": true, "fake_profile": true,
	"scam": true, "safety_concern": true, "underage": true, "other": true,
}

// MiniProfile is the display card shown next to a blocked user. It is nil
// when the user deleted their account.
type MiniProfile struct {
	DisplayName string
	AvatarURL   *string
	AvatarMeta  []byte
}

type Block struct {
	UserID    uuid.UUID
	BlockedAt time.Time
	Reason    *string
	Profile   *MiniProfile
}

type blockRow struct {
	BlockedID   uuid.UUID `db:"blocked_id"`
	CreatedAt   time.Time `db:"created_at"`
	Reason      *string   `db:"reason"`
	Deleted     bool      `db:"deleted"`
	DisplayName *string   `db:"display_name"`
	AvatarURL   *string   `db:"avatar_url"`
	AvatarMeta  []byte    `db:"avatar_meta"`
}

type BlockPage struct {
	Items      []Block
	NextCursor string
}

type blockPos struct {
	At int64     `json:"at"`
	ID uuid.UUID `json:"id"`
}

type ReportInput struct {
	TargetType string
	TargetID   uuid.UUID
	Reason     string
	Details    *string
}

type Report struct {
	ID                uuid.UUID  `db:"id"`
	ReporterID        uuid.UUID  `db:"reporter_id"`
	TargetType        string     `db:"target_type"`
	TargetID          uuid.UUID  `db:"target_id"`
	TargetUserID      uuid.UUID  `db:"target_user_id"`
	Reason            string     `db:"reason"`
	Details           *string    `db:"details"`
	Status            string     `db:"status"`
	ResolutionAction  *string    `db:"resolution_action"`
	ResolutionNote    *string    `db:"resolution_note"`
	ResolvedAt        *time.Time `db:"resolved_at"`
	CreatedAt         time.Time  `db:"created_at"`
	TargetOpenReports int        `db:"target_open_reports"`
}

type ReportPage struct {
	Items      []Report
	NextCursor string
}

type reportPos struct {
	At int64     `json:"at"`
	ID uuid.UUID `json:"id"`
}

type UserState struct {
	ID     uuid.UUID `json:"id"`
	Status string    `json:"status"`
}
