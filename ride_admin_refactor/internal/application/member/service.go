// internal/application/member/service.go
// Member service — user/driver admin lifecycle, search, privilege management.
package member

import (
	"context"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	domainmember "github.com/yourorg/ride-admin-service/internal/domain/member"
	"github.com/yourorg/ride-admin-service/pkg/errors"
	"github.com/yourorg/ride-admin-service/pkg/events"
)

// ─── Ports ────────────────────────────────────────────────────────────────────

type MemberServiceClient interface {
	// GetUserDetail fetches real-time user data from member service.
	GetUserDetail(ctx context.Context, userID uuid.UUID) (*RemoteUserDetail, error)
	// GetDriverDetail fetches driver detail from member service.
	GetDriverDetail(ctx context.Context, driverID uuid.UUID) (*RemoteDriverDetail, error)
	// UpdateUserStatus pushes status change to member service.
	UpdateUserStatus(ctx context.Context, userID uuid.UUID, status string, reason string) error
	// UpdateDriverStatus pushes status change.
	UpdateDriverStatus(ctx context.Context, driverID uuid.UUID, status string, reason string) error
	// VerifyDriver triggers verification workflow on member service.
	VerifyDriver(ctx context.Context, driverID uuid.UUID, approved bool, note string) error
}

type EventPublisher interface {
	Publish(ctx context.Context, topic string, event any) error
}

type AuditLogger interface {
	Log(ctx context.Context, entry AuditEntry) error
}

// ─── Remote DTOs ──────────────────────────────────────────────────────────────

type RemoteUserDetail struct {
	ID           uuid.UUID
	Status       string
	Email        string
	Phone        string
	FullName     string
	TotalTrips   int
	TotalSpent   float64
	CreatedAt    time.Time
	LastActiveAt *time.Time
}

type RemoteDriverDetail struct {
	ID                 uuid.UUID
	Status             string
	Email              string
	Phone              string
	FullName           string
	VerificationStatus string
	TotalTrips         int
	Rating             float64
	AcceptanceRate     float64
	CreatedAt          time.Time
}

// ─── Commands ─────────────────────────────────────────────────────────────────

type SearchUsersCmd struct {
	Filter      domainmember.UserFilter
	Page, Limit int
	SortBy      string
	SortDir     string
}

type SearchDriversCmd struct {
	Filter      domainmember.DriverFilter
	Page, Limit int
}

type BlockMemberCmd struct {
	MemberID   uuid.UUID
	MemberType string // "user" | "driver"
	Reason     string
	ActorID    uuid.UUID
	TraceID    string
}

type SuspendMemberCmd struct {
	MemberID     uuid.UUID
	MemberType   string
	Reason       string
	SuspendUntil *time.Time
	ActorID      uuid.UUID
	TraceID      string
}

type GrantPrivilegeCmd struct {
	MemberID   uuid.UUID
	MemberType string
	CouponID   uuid.UUID
	ActorID    uuid.UUID
	TraceID    string
}

type VerifyDriverCmd struct {
	DriverID uuid.UUID
	Approved bool
	Note     string
	ActorID  uuid.UUID
	TraceID  string
}

type AuditEntry struct {
	ActorID    uuid.UUID
	TraceID    string
	Action     string
	Resource   string
	ResourceID string
	Before     map[string]any
	After      map[string]any
}

// ─── Service ──────────────────────────────────────────────────────────────────

type Service struct {
	userRepo   domainmember.UserRepository
	driverRepo domainmember.DriverRepository
	client     MemberServiceClient
	publisher  EventPublisher
	audit      AuditLogger
	log        *zap.Logger
}

func NewService(
	userRepo domainmember.UserRepository,
	driverRepo domainmember.DriverRepository,
	client MemberServiceClient,
	publisher EventPublisher,
	audit AuditLogger,
	log *zap.Logger,
) *Service {
	return &Service{
		userRepo: userRepo, driverRepo: driverRepo,
		client: client, publisher: publisher,
		audit: audit, log: log,
	}
}

// GetUserWithRealTime fetches local record enriched with live data from member service.
func (s *Service) GetUserWithRealTime(ctx context.Context, userID uuid.UUID) (*domainmember.User, *RemoteUserDetail, error) {
	user, err := s.userRepo.FindByID(userID)
	if err != nil {
		return nil, nil, errors.NotFound("user", userID.String())
	}

	// Enrich from member service (best-effort)
	remote, remErr := s.client.GetUserDetail(ctx, userID)
	if remErr != nil {
		s.log.Warn("failed to fetch remote user detail", zap.Error(remErr), zap.String("user_id", userID.String()))
	}
	return user, remote, nil
}

// SearchUsers runs a filtered, paginated search.
func (s *Service) SearchUsers(ctx context.Context, cmd SearchUsersCmd) ([]*domainmember.User, int, error) {
	return s.userRepo.Search(cmd.Filter, cmd.Page, cmd.Limit)
}

// SearchDrivers runs a filtered, paginated driver search.
func (s *Service) SearchDrivers(ctx context.Context, cmd SearchDriversCmd) ([]*domainmember.Driver, int, error) {
	return s.driverRepo.Search(cmd.Filter, cmd.Page, cmd.Limit)
}

// BlockUser blocks a user via state machine + sync to member service.
func (s *Service) BlockUser(ctx context.Context, cmd BlockMemberCmd) error {
	user, err := s.userRepo.FindByID(cmd.MemberID)
	if err != nil {
		return errors.NotFound("user", cmd.MemberID.String())
	}
	before := map[string]any{"status": user.Status}
	if err := user.Transition(domainmember.StatusBlocked, cmd.ActorID, cmd.Reason); err != nil {
		return err
	}
	if err := s.userRepo.Save(user); err != nil {
		return errors.Wrap(errors.ErrInternal, "failed to save user", err)
	}

	// Sync to member service (gRPC)
	if err := s.client.UpdateUserStatus(ctx, cmd.MemberID, string(domainmember.StatusBlocked), cmd.Reason); err != nil {
		s.log.Error("member service sync failed for block", zap.Error(err))
		// Non-fatal — local state updated, event will eventually sync
	}

	// Publish event
	_ = s.publisher.Publish(ctx, events.TopicMemberBlocked, events.MemberStatusChangedEvent{
		BaseEvent:  events.NewBase(events.TopicMemberBlocked, cmd.ActorID, cmd.TraceID),
		MemberID:   cmd.MemberID,
		MemberType: cmd.MemberType,
		OldStatus:  string(before["status"].(domainmember.MemberStatus)),
		NewStatus:  string(domainmember.StatusBlocked),
		Reason:     cmd.Reason,
	})

	_ = s.audit.Log(ctx, AuditEntry{
		ActorID: cmd.ActorID, TraceID: cmd.TraceID,
		Action: "BLOCK", Resource: "user", ResourceID: cmd.MemberID.String(),
		Before: before, After: map[string]any{"status": domainmember.StatusBlocked, "reason": cmd.Reason},
	})
	return nil
}

// BlockDriver blocks a driver.
func (s *Service) BlockDriver(ctx context.Context, cmd BlockMemberCmd) error {
	driver, err := s.driverRepo.FindByID(cmd.MemberID)
	if err != nil {
		return errors.NotFound("driver", cmd.MemberID.String())
	}
	before := map[string]any{"status": driver.Status}
	if err := driver.Transition(domainmember.StatusBlocked, cmd.ActorID, cmd.Reason); err != nil {
		return err
	}
	if err := s.driverRepo.Save(driver); err != nil {
		return errors.Wrap(errors.ErrInternal, "failed to save driver", err)
	}
	_ = s.client.UpdateDriverStatus(ctx, cmd.MemberID, string(domainmember.StatusBlocked), cmd.Reason)
	_ = s.publisher.Publish(ctx, events.TopicMemberBlocked, events.MemberStatusChangedEvent{
		BaseEvent:  events.NewBase(events.TopicMemberBlocked, cmd.ActorID, cmd.TraceID),
		MemberID:   cmd.MemberID,
		MemberType: "driver",
		OldStatus:  string(before["status"].(domainmember.MemberStatus)),
		NewStatus:  string(domainmember.StatusBlocked),
		Reason:     cmd.Reason,
	})
	_ = s.audit.Log(ctx, AuditEntry{
		ActorID: cmd.ActorID, TraceID: cmd.TraceID,
		Action: "BLOCK", Resource: "driver", ResourceID: cmd.MemberID.String(),
		Before: before, After: map[string]any{"status": domainmember.StatusBlocked},
	})
	return nil
}

// UnblockUser reinstates a blocked user.
func (s *Service) UnblockUser(ctx context.Context, memberID, actorID uuid.UUID, traceID string) error {
	user, err := s.userRepo.FindByID(memberID)
	if err != nil {
		return errors.NotFound("user", memberID.String())
	}
	before := map[string]any{"status": user.Status}
	if err := user.Transition(domainmember.StatusActive, actorID, "unblocked by admin"); err != nil {
		return err
	}
	if err := s.userRepo.Save(user); err != nil {
		return errors.Wrap(errors.ErrInternal, "failed to save user", err)
	}
	_ = s.client.UpdateUserStatus(ctx, memberID, string(domainmember.StatusActive), "")
	_ = s.publisher.Publish(ctx, events.TopicMemberUnblocked, events.MemberStatusChangedEvent{
		BaseEvent:  events.NewBase(events.TopicMemberUnblocked, actorID, traceID),
		MemberID:   memberID,
		MemberType: "user",
		OldStatus:  string(before["status"].(domainmember.MemberStatus)),
		NewStatus:  string(domainmember.StatusActive),
	})
	return nil
}

// VerifyDriver approves or rejects a driver verification.
func (s *Service) VerifyDriver(ctx context.Context, cmd VerifyDriverCmd) error {
	driver, err := s.driverRepo.FindByID(cmd.DriverID)
	if err != nil {
		return errors.NotFound("driver", cmd.DriverID.String())
	}

	if cmd.Approved {
		if err := driver.Verify(cmd.ActorID, cmd.Note); err != nil {
			return err
		}
	} else {
		if err := driver.Reject(cmd.ActorID, cmd.Note); err != nil {
			return err
		}
	}

	if err := s.driverRepo.Save(driver); err != nil {
		return errors.Wrap(errors.ErrInternal, "failed to save driver", err)
	}

	// Sync to member service
	if err := s.client.VerifyDriver(ctx, cmd.DriverID, cmd.Approved, cmd.Note); err != nil {
		s.log.Error("member service verify sync failed", zap.Error(err))
	}

	topic := events.TopicDriverVerified
	if !cmd.Approved {
		topic = events.TopicDriverSuspended
	}
	_ = s.publisher.Publish(ctx, topic, events.MemberStatusChangedEvent{
		BaseEvent:  events.NewBase(topic, cmd.ActorID, cmd.TraceID),
		MemberID:   cmd.DriverID,
		MemberType: "driver",
		NewStatus:  string(driver.Status),
		Reason:     cmd.Note,
	})
	return nil
}

// GrantCouponPrivilege grants a special coupon to a specific member.
func (s *Service) GrantCouponPrivilege(ctx context.Context, cmd GrantPrivilegeCmd) error {
	switch cmd.MemberType {
	case "user":
		user, err := s.userRepo.FindByID(cmd.MemberID)
		if err != nil {
			return errors.NotFound("user", cmd.MemberID.String())
		}
		user.GrantCoupon(cmd.CouponID)
		return s.userRepo.Save(user)
	case "driver":
		driver, err := s.driverRepo.FindByID(cmd.MemberID)
		if err != nil {
			return errors.NotFound("driver", cmd.MemberID.String())
		}
		driver.GrantCoupon(cmd.CouponID)
		return s.driverRepo.Save(driver)
	default:
		return errors.ValidationError("member_type", "must be 'user' or 'driver'")
	}
}

// DeleteUser hard/soft-deletes a user.
func (s *Service) DeleteUser(ctx context.Context, userID, actorID uuid.UUID, traceID string) error {
	user, err := s.userRepo.FindByID(userID)
	if err != nil {
		return errors.NotFound("user", userID.String())
	}
	if err := user.Transition(domainmember.StatusDeleted, actorID, "deleted by admin"); err != nil {
		return err
	}
	if err := s.userRepo.Save(user); err != nil {
		return errors.Wrap(errors.ErrInternal, "failed to delete user", err)
	}
	_ = s.client.UpdateUserStatus(ctx, userID, string(domainmember.StatusDeleted), "")
	_ = s.publisher.Publish(ctx, events.TopicMemberDeleted, map[string]any{
		"member_id": userID, "member_type": "user",
	})
	_ = s.audit.Log(ctx, AuditEntry{
		ActorID: actorID, TraceID: traceID,
		Action: "DELETE", Resource: "user", ResourceID: userID.String(),
	})
	return nil
}
