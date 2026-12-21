package store

import (
	"context"
	"errors"
	"time"

	"github.com/flotilla-paas/flotilla-core/internal/lifecycle"
)

var (
	ErrNotFound            = errors.New("not found")
	ErrConflict            = errors.New("conflict")
	ErrEnvironmentMismatch = errors.New("environment mismatch")
	ErrInvalidOperationID  = errors.New("invalid operation id")
)

type Store interface {
	CreateProject(ctx context.Context, p *Project) error
	GetProject(ctx context.Context, id ProjectID) (*Project, error)
	GetProjectBySlug(ctx context.Context, slug string) (*Project, error)
	ListProjects(ctx context.Context) ([]*Project, error)
	UpdateProject(ctx context.Context, p *Project) error
	DeleteProject(ctx context.Context, id ProjectID) error

	CreateEnvironment(ctx context.Context, e *Environment) error
	GetEnvironment(ctx context.Context, id EnvironmentID) (*Environment, error)
	GetEnvironmentBySlug(ctx context.Context, projectID ProjectID, slug string) (*Environment, error)
	ListEnvironments(ctx context.Context, projectID ProjectID) ([]*Environment, error)
	UpdateEnvironment(ctx context.Context, e *Environment) error
	DeleteEnvironment(ctx context.Context, id EnvironmentID) error

	CreateService(ctx context.Context, s *Service) error
	GetService(ctx context.Context, id ServiceID) (*Service, error)
	ListServices(ctx context.Context, projectID ProjectID) ([]*Service, error)
	ListServicesByEnvironment(ctx context.Context, environmentID EnvironmentID) ([]*Service, error)
	ListAllServices(ctx context.Context) ([]*Service, error)
	UpdateService(ctx context.Context, s *Service) error
	UpdateServiceWithWebhookRef(ctx context.Context, s *Service, ref string) error
	SetDesiredRelease(ctx context.Context, sv *Service, rel *Release) error
	ClearFailedRelease(ctx context.Context, sv *Service, rel *Release) error
	DeleteService(ctx context.Context, id ServiceID) error

	CreateNode(ctx context.Context, n *Node) error
	GetNode(ctx context.Context, id NodeID) (*Node, error)
	ListNodes(ctx context.Context) ([]*Node, error)
	UpdateNode(ctx context.Context, n *Node) error
	SetNodeOnline(ctx context.Context, id NodeID, address string, proxyPort int, agentVersion, osName, arch string, lastSeen time.Time) error
	SetNodeOffline(ctx context.Context, id NodeID) error
	UpdateNodeSettings(ctx context.Context, id NodeID, draining bool, connectionHint string) error
	DeleteNode(ctx context.Context, id NodeID) error
	CreateNodeEnrollmentKey(ctx context.Context, k *NodeEnrollmentKey) error
	ConsumeNodeEnrollmentKey(ctx context.Context, tokenHash string, now time.Time) (*NodeEnrollmentKey, error)
	DeleteNodeEnrollmentKey(ctx context.Context, id NodeEnrollmentKeyID) error

	CreateRelease(ctx context.Context, r *Release) error
	GetRelease(ctx context.Context, id ReleaseID) (*Release, error)
	ListReleases(ctx context.Context, serviceID ServiceID) ([]*Release, error)
	UpdateRelease(ctx context.Context, r *Release) error
	MarkReleaseFailed(ctx context.Context, r *Release) (bool, error)
	CommitRollback(ctx context.Context, sv *Service, rel *Release, vars []*EnvVar) error

	UpsertEnvVar(ctx context.Context, e *EnvVar) error
	GetEnvVar(ctx context.Context, serviceID ServiceID, key string) (*EnvVar, error)
	ListEnvVars(ctx context.Context, serviceID ServiceID) ([]*EnvVar, error)
	DeleteEnvVar(ctx context.Context, serviceID ServiceID, key string) error

	CreateDomain(ctx context.Context, d *Domain) error
	GetDomain(ctx context.Context, id DomainID) (*Domain, error)
	GetDomainByHostname(ctx context.Context, hostname string) (*Domain, error)
	UpdateDomain(ctx context.Context, d *Domain) error
	ListDomains(ctx context.Context, serviceID ServiceID) ([]*Domain, error)
	ListAllDomains(ctx context.Context) ([]*Domain, error)
	DeleteDomain(ctx context.Context, id DomainID) error

	CreateAttachment(ctx context.Context, a *Attachment) error
	ListAttachments(ctx context.Context, serviceID ServiceID) ([]*Attachment, error)
	DeleteAttachment(ctx context.Context, id AttachmentID) error

	CreateBackup(ctx context.Context, b *Backup) error
	GetBackup(ctx context.Context, id BackupID) (*Backup, error)
	ListBackups(ctx context.Context, serviceID ServiceID) ([]*Backup, error)
	DeleteBackup(ctx context.Context, id BackupID) error

	CreateEvent(ctx context.Context, e *DeployEvent) error
	ListEventsPage(ctx context.Context, serviceID ServiceID, before time.Time, beforeID EventID, limit int) ([]*DeployEvent, error)

	CreateMetricSample(ctx context.Context, m *MetricSample) error
	ListMetricSamples(ctx context.Context, serviceID ServiceID, since, until time.Time) ([]*MetricSample, error)
	DeleteMetricSamplesBefore(ctx context.Context, before time.Time) (int64, error)

	CreateOperation(ctx context.Context, op *Operation) error
	UpdateOperation(ctx context.Context, op *Operation) error
	GetOperation(ctx context.Context, id lifecycle.OperationID) (*Operation, error)
	ListOperations(ctx context.Context, filter OperationFilter) ([]*Operation, error)
	AppendOperationEvent(ctx context.Context, ev *OperationEvent) error
	ListOperationEvents(ctx context.Context, id lifecycle.OperationID, after OperationEventID) ([]*OperationEvent, error)
	GetIdempotencyRecord(ctx context.Context, key IdempotencyKey) (*IdempotencyRecord, error)
	CreateIdempotencyRecord(ctx context.Context, rec *IdempotencyRecord) error
	DeleteIdempotencyRecord(ctx context.Context, key IdempotencyKey) error

	CreateWebhookConfig(ctx context.Context, cfg *WebhookConfig) error
	GetWebhookConfig(ctx context.Context, serviceID ServiceID) (*WebhookConfig, error)
	UpdateWebhookConfig(ctx context.Context, cfg *WebhookConfig) error
	GetWebhookDelivery(ctx context.Context, serviceID ServiceID, key WebhookDedupeKey) (*WebhookDelivery, error)
	CreateWebhookDelivery(ctx context.Context, d *WebhookDelivery) error
	CreatePendingWebhookDeploy(ctx context.Context, op *Operation, ev *OperationEvent, p *PendingWebhookDeploy, deliveries []*WebhookDelivery) error
	GetPendingWebhookDeploy(ctx context.Context, serviceID ServiceID) (*PendingWebhookDeploy, error)
	GetPendingWebhookDeployByOperation(ctx context.Context, opID lifecycle.OperationID) (*PendingWebhookDeploy, error)
	DeletePendingWebhookDeploy(ctx context.Context, serviceID ServiceID, opID lifecycle.OperationID) error

	GetAdmin(ctx context.Context) (*Admin, error)
	CreateAdmin(ctx context.Context, a *Admin) error
	CreateAdminWithOneTimeToken(ctx context.Context, a *Admin, tokenHash string, purpose OneTimeTokenPurpose, now time.Time) error
	SetAdminPasswordAndRevokeAll(ctx context.Context, adminID AdminID, oldHash, newHash string, now time.Time) error

	ReplaceOneTimeToken(ctx context.Context, t *OneTimeToken) error
	ValidOneTimeToken(ctx context.Context, tokenHash string, purpose OneTimeTokenPurpose, now time.Time) (bool, error)

	CreateSession(ctx context.Context, s *Session) error
	CreateSessionIfPasswordUnchanged(ctx context.Context, adminID AdminID, passwordHash string, s *Session) error
	CreateSessionWithConsoleHandoffIfPasswordUnchanged(ctx context.Context, adminID AdminID, passwordHash string, s *Session, h *ConsoleHandoff) error
	GetSessionByTokenHash(ctx context.Context, tokenHash string) (*Session, error)
	TouchSession(ctx context.Context, s SessionID, lastSeen, idleExpires time.Time) error
	RevokeSession(ctx context.Context, s SessionID, now time.Time) error
	RevokeAllSessions(ctx context.Context, adminID AdminID, now time.Time) error
	CreateConsoleHandoff(ctx context.Context, h *ConsoleHandoff) error
	ExchangeConsoleHandoff(ctx context.Context, tokenHash string, now time.Time, cs *ConsoleSession) (*Session, error)
	GetConsoleSessionByTokenHash(ctx context.Context, tokenHash string) (*ConsoleSession, *Session, error)

	CreateAPIToken(ctx context.Context, t *APIToken) error
	CreateAPITokenIfCredentialValid(ctx context.Context, adminID AdminID, passwordHash string, sessionID SessionID, tokenID APITokenID, now time.Time, t *APIToken) error
	ListAPITokens(ctx context.Context) ([]*APIToken, error)
	GetAPITokenByTokenHash(ctx context.Context, tokenHash string) (*APIToken, error)
	TouchAPIToken(ctx context.Context, t APITokenID, now time.Time) error
	RevokeAPIToken(ctx context.Context, t APITokenID, now time.Time) error

	Close() error
}
