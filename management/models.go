package management

import (
	"encoding/json"
	"fmt"
	"log/slog"
)

// Every model keeps the object it was decoded from as Raw, so a field the
// API adds later is readable before this SDK names it. Timestamps are kept as
// the ISO 8601 strings the API sends. A field the API sends as null or leaves
// out is the zero value; an optional boolean is a *bool.

// decodeWithRaw decodes b into dst (a pointer to a type without its own
// UnmarshalJSON) and b again into raw.
func decodeWithRaw(b []byte, dst any, raw *map[string]any) error {
	if err := json.Unmarshal(b, dst); err != nil {
		return err
	}
	return json.Unmarshal(b, raw)
}

// Page is one page of a list: Items, and the NextCursor to pass as After for
// the next page ("" on the last page).
type Page[T any] struct {
	Items      []T
	NextCursor string
}

// HasMore reports whether there is a next page.
func (p *Page[T]) HasMore() bool { return p.NextCursor != "" }

// KeyInfo is the management key a request was made with: its name and
// scope ("read" or "write") only.
type KeyInfo struct {
	Name  string         `json:"name"`
	Scope string         `json:"scope"`
	Raw   map[string]any `json:"-"`
}

func (m *KeyInfo) UnmarshalJSON(b []byte) error {
	type a KeyInfo
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// Organization is GET /organization: the organization the key belongs to.
type Organization struct {
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	Domain string         `json:"domain"`
	Slug   string         `json:"slug"`
	Key    *KeyInfo       `json:"key"`
	Raw    map[string]any `json:"-"`
}

func (m *Organization) UnmarshalJSON(b []byte) error {
	type a Organization
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// APIWarning is a warning beside a 2xx answer, e.g.
// assignment_derives_nothing.
type APIWarning struct {
	Code                 ErrorCode      `json:"code"`
	Message              string         `json:"message"`
	ClientOrganizationID string         `json:"client_organization_id"`
	EnvironmentID        string         `json:"environment_id"`
	Raw                  map[string]any `json:"-"`
}

func (m *APIWarning) UnmarshalJSON(b []byte) error {
	type a APIWarning
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// Deleted is the answer to a DELETE. StillGrantedByPackage is set only for a
// client's direct grant, and Warnings only for a package endpoint.
type Deleted struct {
	ID                    string         `json:"id"`
	Deleted               bool           `json:"deleted"`
	StillGrantedByPackage *bool          `json:"still_granted_by_package"`
	Warnings              []APIWarning   `json:"-"`
	Raw                   map[string]any `json:"-"`
}

func (m *Deleted) UnmarshalJSON(b []byte) error {
	type a Deleted
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// APIPackage is an API package: a named set of endpoints a client can be
// assigned.
type APIPackage struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	OrganizationID string         `json:"organization_id"`
	InsertedAt     string         `json:"inserted_at"`
	UpdatedAt      string         `json:"updated_at"`
	Raw            map[string]any `json:"-"`
}

func (m *APIPackage) UnmarshalJSON(b []byte) error {
	type a APIPackage
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// EndpointRef is the endpoint a package entry names.
type EndpointRef struct {
	ID     string         `json:"id"`
	Path   string         `json:"path"`
	Action string         `json:"action"`
	Raw    map[string]any `json:"-"`
}

func (m *EndpointRef) UnmarshalJSON(b []byte) error {
	type a EndpointRef
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// PackageEndpoint is one entry of what an API package publishes: an endpoint
// of an application (or, with AllEndpoints, every endpoint of it) in one
// environment. Its ID is the access id that removes it.
type PackageEndpoint struct {
	ID            string         `json:"id"`
	APIPackageID  string         `json:"api_package_id"`
	ApplicationID string         `json:"application_id"`
	EndpointID    string         `json:"endpoint_id"`
	AllEndpoints  bool           `json:"all_endpoints"`
	Endpoint      *EndpointRef   `json:"endpoint"`
	EnvironmentID string         `json:"environment_id"`
	InsertedAt    string         `json:"inserted_at"`
	Raw           map[string]any `json:"-"`
}

func (m *PackageEndpoint) UnmarshalJSON(b []byte) error {
	type a PackageEndpoint
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// PackageEndpointAdded is the answer to adding an endpoint to a package: the
// new entry and the client assignments of the package that now derive no
// grant.
type PackageEndpointAdded struct {
	Endpoint PackageEndpoint
	Warnings []APIWarning
}

// Endpoint is an endpoint of one of the organization's applications.
type Endpoint struct {
	ID            string         `json:"id"`
	ApplicationID string         `json:"application_id"`
	Path          string         `json:"path"`
	Action        string         `json:"action"`
	Public        *bool          `json:"public"`
	InsertedAt    string         `json:"inserted_at"`
	UpdatedAt     string         `json:"updated_at"`
	Raw           map[string]any `json:"-"`
}

func (m *Endpoint) UnmarshalJSON(b []byte) error {
	type a Endpoint
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// Contact is a contact shared with a client.
type Contact struct {
	ID          string         `json:"id"`
	Email       string         `json:"email"`
	FirstName   string         `json:"first_name"`
	LastName    string         `json:"last_name"`
	Title       string         `json:"title"`
	PhoneNumber string         `json:"phone_number"`
	Raw         map[string]any `json:"-"`
}

func (m *Contact) UnmarshalJSON(b []byte) error {
	type a Contact
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// OrganizationRef names an organization.
type OrganizationRef struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Raw  map[string]any `json:"-"`
}

func (m *OrganizationRef) UnmarshalJSON(b []byte) error {
	type a OrganizationRef
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// Refusal says why a pre-assigned package or grant could not be applied when
// the client accepted.
type Refusal struct {
	Code    ErrorCode      `json:"code"`
	Message string         `json:"message"`
	At      string         `json:"at"`
	Raw     map[string]any `json:"-"`
}

func (m *Refusal) UnmarshalJSON(b []byte) error {
	type a Refusal
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// PackageAssignment is an API package a client holds (Status "active"), one
// set up for a client that has not accepted yet ("pending"), or one that
// could not be applied when it did ("refused", see Refusal).
type PackageAssignment struct {
	ID             string         `json:"id"`
	APIPackageID   string         `json:"api_package_id"`
	APIPackageName string         `json:"api_package_name"`
	EnvironmentID  string         `json:"environment_id"`
	Status         string         `json:"status"`
	Refusal        *Refusal       `json:"refusal"`
	InsertedAt     string         `json:"inserted_at"`
	UpdatedAt      string         `json:"updated_at"`
	Raw            map[string]any `json:"-"`
}

func (m *PackageAssignment) UnmarshalJSON(b []byte) error {
	type a PackageAssignment
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// Grant is a grant a client (the source) holds directly to one of your
// applications (the target). An empty TargetEndpointID (AllEndpoints) covers
// every endpoint of the target application.
type Grant struct {
	ID                         string         `json:"id"`
	ClientOrganizationID       string         `json:"client_organization_id"`
	TargetApplicationID        string         `json:"target_application_id"`
	TargetEndpointID           string         `json:"target_endpoint_id"`
	AllEndpoints               bool           `json:"all_endpoints"`
	EnvironmentID              string         `json:"environment_id"`
	AlsoGrantedByAPIPackageIDs []string       `json:"also_granted_by_api_package_ids"`
	SyncedAt                   string         `json:"synced_at"`
	Status                     string         `json:"status"`
	Refusal                    *Refusal       `json:"refusal"`
	InsertedAt                 string         `json:"inserted_at"`
	UpdatedAt                  string         `json:"updated_at"`
	Raw                        map[string]any `json:"-"`
}

func (m *Grant) UnmarshalJSON(b []byte) error { type a Grant; return decodeWithRaw(b, (*a)(m), &m.Raw) }

// PreAssignments is what a client was set up to get before it accepted and
// is not an assignment or a grant yet (pending, or refused on accept).
type PreAssignments struct {
	Packages []PackageAssignment `json:"packages"`
	Grants   []Grant             `json:"grants"`
}

// ClientRecord is a client of the key's organization: a client invite,
// "pending" or "accepted", or a managed client (the Python SDK's Client
// model, named apart from the API Client here). InviteCode is set only while
// pending and only for a write key; it is a bearer secret, so String leaves
// it out. Contacts and PreAssignments are set on a single client only.
type ClientRecord struct {
	ID                 string           `json:"id"`
	Name               string           `json:"name"`
	Status             string           `json:"status"`
	AcceptedAt         string           `json:"accepted_at"`
	Managed            bool             `json:"managed"`
	ClaimedAt          string           `json:"claimed_at"`
	OwnerEmail         string           `json:"owner_email"`
	ClientOrganization *OrganizationRef `json:"client_organization"`
	InviteCode         string           `json:"invite_code"`
	Contacts           []Contact        `json:"contacts"`
	PreAssignments     *PreAssignments  `json:"pre_assignments"`
	InsertedAt         string           `json:"inserted_at"`
	UpdatedAt          string           `json:"updated_at"`
	Raw                map[string]any   `json:"-"`
}

func (m *ClientRecord) UnmarshalJSON(b []byte) error {
	type a ClientRecord
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// String leaves out the invite code.
func (m ClientRecord) String() string {
	return fmt.Sprintf("ClientRecord{ID:%s Name:%q Status:%s Managed:%t OwnerEmail:%q InviteCode:%s}",
		m.ID, m.Name, m.Status, m.Managed, m.OwnerEmail, redacted(m.InviteCode))
}

// GoString leaves out the invite code.
func (m ClientRecord) GoString() string { return "management." + m.String() }

// LogValue leaves out the invite code.
func (m ClientRecord) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", m.ID), slog.String("name", m.Name), slog.String("status", m.Status))
}

// ClaimInvite is a claim invite sent to a managed client's customer.
type ClaimInvite struct {
	ClientID  string         `json:"client_id"`
	Email     string         `json:"email"`
	SentAt    string         `json:"sent_at"`
	ExpiresAt string         `json:"expires_at"`
	Raw       map[string]any `json:"-"`
}

func (m *ClaimInvite) UnmarshalJSON(b []byte) error {
	type a ClaimInvite
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// PortalSession is a single-use link into a managed client's EndPointBlank
// portal, for its owner. URL is a bearer secret until it expires (60 seconds
// after it is minted), so String leaves it out. ReturnURL is "" when none was
// given.
type PortalSession struct {
	ClientID  string         `json:"client_id"`
	URL       string         `json:"url"`
	ExpiresAt string         `json:"expires_at"`
	ReturnURL string         `json:"return_url"`
	Raw       map[string]any `json:"-"`
}

func (m *PortalSession) UnmarshalJSON(b []byte) error {
	type a PortalSession
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// String leaves out the URL.
func (m PortalSession) String() string {
	return fmt.Sprintf("PortalSession{ClientID:%s URL:%s ExpiresAt:%s ReturnURL:%q}",
		m.ClientID, redacted(m.URL), m.ExpiresAt, m.ReturnURL)
}

// GoString leaves out the URL.
func (m PortalSession) GoString() string { return "management." + m.String() }

// LogValue leaves out the URL.
func (m PortalSession) LogValue() slog.Value {
	return slog.GroupValue(slog.String("client_id", m.ClientID), slog.String("expires_at", m.ExpiresAt))
}

// Application is an application of the organization.
type Application struct {
	ID                  string         `json:"id"`
	Name                string         `json:"name"`
	Public              *bool          `json:"public"`
	OrganizationGroupID string         `json:"organization_group_id"`
	SyncedAt            string         `json:"synced_at"`
	InsertedAt          string         `json:"inserted_at"`
	UpdatedAt           string         `json:"updated_at"`
	Raw                 map[string]any `json:"-"`
}

func (m *Application) UnmarshalJSON(b []byte) error {
	type a Application
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// Environment is an environment. Production is the system-managed one, which
// can't be changed or deleted.
type Environment struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Domain     string         `json:"domain"`
	IsDefault  *bool          `json:"is_default"`
	Production *bool          `json:"production"`
	SyncedAt   string         `json:"synced_at"`
	InsertedAt string         `json:"inserted_at"`
	UpdatedAt  string         `json:"updated_at"`
	Raw        map[string]any `json:"-"`
}

func (m *Environment) UnmarshalJSON(b []byte) error {
	type a Environment
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// IsProduction reports whether this is the production environment.
func (m Environment) IsProduction() bool { return m.Production != nil && *m.Production }

// ApplicationEnvironment is an application placed in an environment at a
// base URL.
type ApplicationEnvironment struct {
	ID            string         `json:"id"`
	ApplicationID string         `json:"application_id"`
	EnvironmentID string         `json:"environment_id"`
	BaseURL       string         `json:"base_url"`
	SyncedAt      string         `json:"synced_at"`
	InsertedAt    string         `json:"inserted_at"`
	UpdatedAt     string         `json:"updated_at"`
	Raw           map[string]any `json:"-"`
}

func (m *ApplicationEnvironment) UnmarshalJSON(b []byte) error {
	type a ApplicationEnvironment
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// CredentialEnvironment names the environment a credential belongs to.
type CredentialEnvironment struct {
	ID   string         `json:"id"`
	Name string         `json:"name"`
	Raw  map[string]any `json:"-"`
}

func (m *CredentialEnvironment) UnmarshalJSON(b []byte) error {
	type a CredentialEnvironment
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// PreviousSecret is the secret a rotation replaced, while it still
// authenticates.
type PreviousSecret struct {
	Last4     string         `json:"last_4"`
	ExpiresAt string         `json:"expires_at"`
	Raw       map[string]any `json:"-"`
}

func (m *PreviousSecret) UnmarshalJSON(b []byte) error {
	type a PreviousSecret
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// Credential is a runtime client credential. ClientSecret is set only on
// the answer to a create or a rotate -- the one time the API returns it --
// and is "" on every read. String, GoString and LogValue leave it out (Raw
// holds it too), and this SDK never logs it: store it where your runtime
// reads its credentials, and do not print it.
type Credential struct {
	ID                       string                 `json:"id"`
	ClientID                 string                 `json:"client_id"`
	SecretLast4              string                 `json:"secret_last_4"`
	ApplicationEnvironmentID string                 `json:"application_environment_id"`
	ApplicationID            string                 `json:"application_id"`
	Environment              *CredentialEnvironment `json:"environment"`
	PreviousSecret           *PreviousSecret        `json:"previous_secret"`
	ExpiredAt                string                 `json:"expired_at"`
	CreatedAt                string                 `json:"created_at"`
	UpdatedAt                string                 `json:"updated_at"`
	ClientSecret             string                 `json:"client_secret"`
	Raw                      map[string]any         `json:"-"`
}

func (m *Credential) UnmarshalJSON(b []byte) error {
	type a Credential
	return decodeWithRaw(b, (*a)(m), &m.Raw)
}

// String leaves out the client secret.
func (m Credential) String() string {
	return fmt.Sprintf("Credential{ID:%s ClientID:%s SecretLast4:%s ApplicationEnvironmentID:%s ClientSecret:%s}",
		m.ID, m.ClientID, m.SecretLast4, m.ApplicationEnvironmentID, redacted(m.ClientSecret))
}

// GoString leaves out the client secret.
func (m Credential) GoString() string { return "management." + m.String() }

// LogValue leaves out the client secret.
func (m Credential) LogValue() slog.Value {
	return slog.GroupValue(slog.String("id", m.ID), slog.String("client_id", m.ClientID),
		slog.String("secret_last_4", m.SecretLast4))
}

func redacted(s string) string {
	if s == "" {
		return `""`
	}
	return "[redacted]"
}
