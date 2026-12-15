package protocol

const (
	MethodConnectionCatalog        = "connection.catalog"
	MethodConnectionPreview        = "connection.preview"
	MethodConnectionAdd            = "connection.add"
	MethodConnectionUpdate         = "connection.update"
	MethodConnectionRefresh        = "connection.refresh"
	MethodConnectionReview         = "connection.review"
	MethodConnectionReviewRequest  = "connection.review.request"
	MethodConnectionReviewWithdraw = "connection.review.withdraw"
)

type ConnectionBinding struct {
	Tab         string `json:"tab,omitempty"`
	GatewayLink string `json:"gateway_link,omitempty"`
}

type ConnectionCatalogParams struct {
	Entry string `json:"entry,omitempty"`
	ConnectionBinding
	ID          string `json:"id,omitempty"`
	Cursor      string `json:"cursor,omitempty"`
	RemovalOnly bool   `json:"removal_only,omitempty"`
}

type ConnectionEntry struct {
	ConnectionID string `json:"connection_id"`
	RequestID    string `json:"request_id,omitempty"`
	Action       string `json:"action"`
	Settled      bool   `json:"settled"`
}

type ConnectionCatalogResult struct {
	Target      *ConnectionEntry `json:"target,omitempty"`
	ImageError  string           `json:"image_error,omitempty"`
	Tab         string           `json:"tab,omitempty"`
	Admin       bool             `json:"admin"`
	Connections []ConnectionRow  `json:"connections,omitempty"`
	Tools       []ConnectionTool `json:"tools,omitempty"`
	Images      []string         `json:"images,omitempty"`
	NextCursor  string           `json:"next_cursor,omitempty"`
}

type ConnectionDestination struct {
	Endpoint              string   `json:"endpoint"`
	Issuer                string   `json:"issuer"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint,omitempty"`
	Scopes                []string `json:"scopes"`
	Callback              string   `json:"callback"`
	Digest                string   `json:"digest"`
}

type ConnectionRow struct {
	ConfigurationRequired bool                   `json:"configuration_required,omitempty"`
	ID                    string                 `json:"id"`
	Generation            int64                  `json:"generation"`
	Label                 string                 `json:"label"`
	Transport             string                 `json:"transport"`
	Endpoint              string                 `json:"endpoint,omitempty"`
	ImageID               string                 `json:"image_id,omitempty"`
	AuthKind              string                 `json:"auth_kind"`
	OAuthMode             string                 `json:"oauth_mode,omitempty"`
	AuthMethod            string                 `json:"auth_method,omitempty"`
	ClientID              string                 `json:"client_id,omitempty"`
	HasClientSecret       bool                   `json:"has_client_secret,omitempty"`
	Destination           *ConnectionDestination `json:"destination,omitempty"`
	Disabled              bool                   `json:"disabled"`
	SignedIn              bool                   `json:"signed_in"`
	Epoch                 string                 `json:"epoch,omitempty"`
	ListRevision          int64                  `json:"list_revision"`
	Reviewed              int                    `json:"reviewed"`
	AwaitingReview        int                    `json:"awaiting_review"`
	Requests              int                    `json:"requests"`
}

type ConnectionTool struct {
	Name             string `json:"name"`
	Title            string `json:"title,omitempty"`
	Description      string `json:"description,omitempty"`
	InputSchemaText  string `json:"input_schema_text"`
	OutputSchemaText string `json:"output_schema_text,omitempty"`
	AnnotationsText  string `json:"annotations_text,omitempty"`
	Pin              string `json:"pin"`
	Class            string `json:"class"`
	ToolRevision     int64  `json:"tool_revision"`
	ReviewRevision   int64  `json:"review_revision"`
	Reviewed         bool   `json:"reviewed"`
	RequestID        string `json:"request_id,omitempty"`
	Shared           bool   `json:"shared,omitempty"`
	ExpiresAt        string `json:"expires_at,omitempty"`
}

type ConnectionPreviewParams struct {
	ConnectionBinding
	Endpoint   string   `json:"endpoint"`
	OAuthMode  string   `json:"oauth_mode"`
	AuthMethod string   `json:"auth_method,omitempty"`
	ClientID   string   `json:"client_id,omitempty"`
	Scopes     []string `json:"scopes,omitempty"`
}

type ConnectionConfigParams struct {
	ConnectionPreviewParams
	ID           string `json:"id,omitempty"`
	Generation   int64  `json:"generation,omitempty"`
	Label        string `json:"label,omitempty"`
	Transport    string `json:"transport,omitempty"`
	ImageID      string `json:"image_id,omitempty"`
	AuthKind     string `json:"auth_kind,omitempty"`
	Digest       string `json:"digest,omitempty"`
	ClientSecret string `json:"client_secret,omitempty"`
	Disabled     *bool  `json:"disabled,omitempty"`
}

type ConnectionRefreshParams struct {
	ConnectionBinding
	ID         string `json:"id"`
	Generation int64  `json:"generation"`
	Epoch      string `json:"epoch"`
}

type ConnectionReviewParams struct {
	ConnectionRefreshParams
	Name           string `json:"name"`
	Pin            string `json:"pin"`
	Class          string `json:"class,omitempty"`
	ToolRevision   int64  `json:"tool_revision"`
	ReviewRevision int64  `json:"review_revision"`
	RequestID      string `json:"request_id,omitempty"`
	Consent        bool   `json:"consent,omitempty"`
}
