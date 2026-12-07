package aisdk

import (
	"encoding/json"

	"github.com/signalridge/aisdk-go/internal/httpx"
	"github.com/signalridge/aisdk-go/internal/schema"
	"github.com/signalridge/aisdk-go/spec"
)

// Version and DefaultUserAgent identify aisdk-go on outbound HTTP requests.
const (
	Version          = httpx.Version
	DefaultUserAgent = httpx.DefaultUserAgent
)

// SchemaFromType derives a Draft 2020-12 JSON Schema from Go type T's json and
// jsonschema struct tags (for use with [WithSchema] or [ToolDefinition]).
func SchemaFromType[T any]() (json.RawMessage, error) {
	return schema.FromType[T]()
}

// Re-exported core interfaces and types from spec for convenient single-package imports.
type (
	LanguageModel     = spec.LanguageModel
	EmbeddingModel    = spec.EmbeddingModel
	RerankingModel    = spec.RerankingModel
	Provider          = spec.Provider
	ModelCapabilities = spec.ModelCapabilities
	RequestHook       = spec.RequestHook
	TokenSource       = spec.TokenSource

	Role             = spec.Role
	Message          = spec.Message
	ContentPart      = spec.ContentPart
	ContentParts     = spec.ContentParts
	ContentPartType  = spec.ContentPartType
	TextPart         = spec.TextPart
	ImagePart        = spec.ImagePart
	FilePart         = spec.FilePart
	ReasoningPart    = spec.ReasoningPart
	ToolCallPart     = spec.ToolCallPart
	ToolResultPart   = spec.ToolResultPart
	ToolResultOutput = spec.ToolResultOutput
	SourcePart       = spec.SourcePart

	ToolDefinition     = spec.ToolDefinition
	ToolChoice         = spec.ToolChoice
	ToolChoiceType     = spec.ToolChoiceType
	ResponseFormat     = spec.ResponseFormat
	ResponseFormatType = spec.ResponseFormatType

	FinishReason     = spec.FinishReason
	Usage            = spec.Usage
	Warning          = spec.Warning
	RequestMetadata  = spec.RequestMetadata
	ResponseMetadata = spec.ResponseMetadata
	StreamPart       = spec.StreamPart
	StreamPartType   = spec.StreamPartType

	ProviderOptions  = spec.ProviderOptions
	ProviderMetadata = spec.ProviderMetadata
	RerankDocument   = spec.RerankDocument
	RankedResult     = spec.RankedResult
	RerankUsage      = spec.RerankUsage
	EmbedUsage       = spec.EmbedUsage

	APIError                = spec.APIError
	RateLimitError          = spec.RateLimitError
	AuthError               = spec.AuthError
	MissingSessionError     = spec.MissingSessionError
	ContextLengthError      = spec.ContextLengthError
	ContentFilterError      = spec.ContentFilterError
	NoObjectGeneratedError  = spec.NoObjectGeneratedError
	SchemaValidationError   = spec.SchemaValidationError
	UnsupportedFeatureError = spec.UnsupportedFeatureError
	InvalidResponseError    = spec.InvalidResponseError
)

// Re-exported sentinel errors.
var (
	ErrAPI                = spec.ErrAPI
	ErrRateLimit          = spec.ErrRateLimit
	ErrAuth               = spec.ErrAuth
	ErrContextLength      = spec.ErrContextLength
	ErrContentFilter      = spec.ErrContentFilter
	ErrInvalidRequest     = spec.ErrInvalidRequest
	ErrMissingSession     = spec.ErrMissingSession
	ErrModelNotFound      = spec.ErrModelNotFound
	ErrOverloaded         = spec.ErrOverloaded
	ErrNoObjectGenerated  = spec.ErrNoObjectGenerated
	ErrSchemaValidation   = spec.ErrSchemaValidation
	ErrUnsupportedFeature = spec.ErrUnsupportedFeature
	ErrInvalidResponse    = spec.ErrInvalidResponse
)

// Re-exported role constants.
const (
	RoleSystem    = spec.RoleSystem
	RoleUser      = spec.RoleUser
	RoleAssistant = spec.RoleAssistant
	RoleTool      = spec.RoleTool
)

// Re-exported finish reason constants.
const (
	FinishReasonStop          = spec.FinishReasonStop
	FinishReasonLength        = spec.FinishReasonLength
	FinishReasonContentFilter = spec.FinishReasonContentFilter
	FinishReasonToolCalls     = spec.FinishReasonToolCalls
	FinishReasonError         = spec.FinishReasonError
	FinishReasonOther         = spec.FinishReasonOther
)

// Re-exported tool choice constants.
const (
	ToolChoiceAuto     = spec.ToolChoiceAuto
	ToolChoiceNone     = spec.ToolChoiceNone
	ToolChoiceRequired = spec.ToolChoiceRequired
	ToolChoiceTool     = spec.ToolChoiceTool
)

// Re-exported message & content constructors.
var (
	SystemMessage    = spec.SystemMessage
	UserMessage      = spec.UserMessage
	UserParts        = spec.UserParts
	AssistantMessage = spec.AssistantMessage
	AssistantParts   = spec.AssistantParts
	ToolMessage      = spec.ToolMessage

	Text            = spec.Text
	ImageURL        = spec.ImageURL
	ImageBytes      = spec.ImageBytes
	FileBytes       = spec.FileBytes
	FileURL         = spec.FileURL
	PDFBytes        = spec.PDFBytes
	PDFURL          = spec.PDFURL
	ToolResultText  = spec.ToolResultText
	ToolResultJSON  = spec.ToolResultJSON
	ToolResultError = spec.ToolResultError
)
