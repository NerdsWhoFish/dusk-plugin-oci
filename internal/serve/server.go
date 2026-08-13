// Package serve implements PluginService over the socket the host provides.
package serve

import (
	"context"
	"strconv"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	duskv1alpha1 "github.com/NerdsWhoFish/dusk-plugin-sdk/gen/dusk/v1alpha1"

	"github.com/NerdsWhoFish/dusk-plugin-oci/pkg/registry"
)

// PluginID names this plugin to the host and scopes its observations.
const PluginID = "oci"

// SchemaVersion is the contract this plugin was compiled against.
const SchemaVersion = "v1alpha1"

// Connect opens a registry client. Injectable so tests need no registry.
type Connect func(settings Settings) *registry.Client

// Server implements duskv1alpha1.PluginServiceServer.
type Server struct {
	duskv1alpha1.UnimplementedPluginServiceServer

	// Version is the plugin's own release, reported by Describe.
	Version string

	// Connect defaults to a client built from the configuration.
	Connect Connect
}

func (s *Server) connect() Connect {
	if s.Connect != nil {
		return s.Connect
	}
	return Open
}

// Open builds the client one configuration describes, including the vendor API
// when the configuration asked for one.
func Open(settings Settings) *registry.Client {
	client := &registry.Client{
		Host:      settings.Registry,
		Scheme:    settings.Scheme(),
		Username:  settings.Username,
		Password:  settings.Password,
		Namespace: settings.Namespace,
		Observed:  settings.Repositories,
		TagLimit:  settings.TagLimit,
		Pinned:    settings.Pinned,
	}
	if settings.VendorAPI == VendorHarbor {
		client.Vendor = &registry.HarborAPI{Client: client}
	}
	return client
}

// Describe declares what this plugin emits, what it needs, and the two reads it
// offers past the tag cap.
func (s *Server) Describe(context.Context, *duskv1alpha1.DescribeRequest) (*duskv1alpha1.DescribeResponse, error) {
	return &duskv1alpha1.DescribeResponse{
		PluginId:      PluginID,
		Version:       s.Version,
		SchemaVersion: SchemaVersion,
		EmitsKinds:    []string{registry.KindRegistry, registry.KindImage},
		ConfigFields:  configFields(),
		Actions:       actions(),
		Ui:            views(),

		// One registry is one quota, and a public one is measured in pulls per
		// hour per address rather than per credential.
		Budget: &duskv1alpha1.SourceBudget{
			KeyFields:     []string{"registry"},
			MaxConcurrent: 1,
		},
	}, nil
}

func views() []*duskv1alpha1.UIContribution {
	return []*duskv1alpha1.UIContribution{
		{
			// Declared rather than drawn: this is a set of fields about one
			// repository, so it needs no JavaScript and therefore no decision
			// about trusting any.
			Title:          "This image",
			AppliesToKinds: []string{registry.KindImage},
			Spec: &duskv1alpha1.ViewSpec{
				Layout: duskv1alpha1.ViewLayout_VIEW_LAYOUT_BADGES,
				Empty:  "Nothing has been read about this image yet.",
				Fields: []*duskv1alpha1.ViewField{
					{Source: "reference", Label: "Pull", Format: duskv1alpha1.ViewFormat_VIEW_FORMAT_CODE},
					{Source: "tag", Label: "Tag", Format: duskv1alpha1.ViewFormat_VIEW_FORMAT_BADGE},
					{Source: "digest", Label: "Digest", Format: duskv1alpha1.ViewFormat_VIEW_FORMAT_CODE},
					{Source: "platforms", Label: "Platforms"},
					{Source: "size", Label: "Stored size"},
					{Source: "created", Label: "Built", Format: duskv1alpha1.ViewFormat_VIEW_FORMAT_TIMESTAMP},
					{Source: "pushed", Label: "Pushed", Format: duskv1alpha1.ViewFormat_VIEW_FORMAT_TIMESTAMP},
					{Source: "tags", Label: "Tags carried"},
					{Source: "tag_count", Label: "Tags in registry"},
					{Source: "revision", Label: "Revision", Format: duskv1alpha1.ViewFormat_VIEW_FORMAT_CODE},
					{Source: "source", Label: "Source"},
				},
			},
		},
		{
			Title:          "This registry",
			AppliesToKinds: []string{registry.KindRegistry},
			Spec: &duskv1alpha1.ViewSpec{
				Layout: duskv1alpha1.ViewLayout_VIEW_LAYOUT_BADGES,
				Empty:  "Nothing has been read from this registry yet.",
				Fields: []*duskv1alpha1.ViewField{
					{Source: "host", Label: "Host", Format: duskv1alpha1.ViewFormat_VIEW_FORMAT_CODE},
					{Source: "api", Label: "Read through"},
					{Source: "repositories", Label: "Repositories"},
					{Source: "discovery", Label: "Repositories found by"},
				},
			},
		},
	}
}

func configFields() []*duskv1alpha1.ConfigField {
	return []*duskv1alpha1.ConfigField{
		{
			Name:     "registry",
			Label:    "Registry host",
			Help:     "The host, with a port if it uses one, such as ghcr.io or registry.example.com:5000. No scheme and no path.",
			Type:     duskv1alpha1.ConfigFieldType_CONFIG_FIELD_TYPE_STRING,
			Required: true,
		},
		{
			Name:  "repositories",
			Label: "Repositories",
			Help:  "Comma separated, such as library/postgres. Leave empty to ask the registry to list its own, which GHCR and Docker Hub both refuse.",
			Type:  duskv1alpha1.ConfigFieldType_CONFIG_FIELD_TYPE_STRING,
		},
		{
			Name:  "username",
			Label: "Username",
			Help:  "Leave empty to read anonymously, which is enough for a public repository. For GHCR any username works with a token as the password.",
			Type:  duskv1alpha1.ConfigFieldType_CONFIG_FIELD_TYPE_STRING,
		},
		{
			Name:      "password",
			Label:     "Password or token",
			Help:      "A robot account, an access token or a personal access token. Entered here and never read back.",
			Type:      duskv1alpha1.ConfigFieldType_CONFIG_FIELD_TYPE_STRING,
			Sensitive: true,
		},
		{
			Name:         "tag_limit",
			Label:        "Tags per repository",
			Help:         "How many tags each repository contributes. A registry holds thousands and a catalog full of them is a catalog nobody can search.",
			Type:         duskv1alpha1.ConfigFieldType_CONFIG_FIELD_TYPE_INT,
			DefaultValue: strconv.Itoa(registry.DefaultLimit),
		},
		{
			Name:         "pinned_tags",
			Label:        "Tags always carried",
			Help:         "Comma separated. These survive the limit, because the tag most things pull is rarely the highest version.",
			Type:         duskv1alpha1.ConfigFieldType_CONFIG_FIELD_TYPE_STRING,
			DefaultValue: strings.Join(registry.DefaultPinned, ","),
		},
		{
			Name:         "vendor_api",
			Label:        "Vendor API",
			Help:         "Harbor also reports when a tag was pushed, and the size of an artifact without adding it up a platform at a time. Anything else reads through the OCI API alone.",
			Type:         duskv1alpha1.ConfigFieldType_CONFIG_FIELD_TYPE_ENUM,
			EnumValues:   []string{VendorNone, VendorHarbor},
			DefaultValue: VendorNone,
		},
		{
			Name:  "plain_http",
			Label: "Plain HTTP",
			Help:  "For a registry reached without TLS, such as one forwarded out of a cluster. Off everywhere else.",
			Type:  duskv1alpha1.ConfigFieldType_CONFIG_FIELD_TYPE_BOOL,
		},
		{
			Name:  "namespace",
			Label: "Namespace",
			Help:  "What refs are namespaced by. Defaults to the registry host.",
			Type:  duskv1alpha1.ConfigFieldType_CONFIG_FIELD_TYPE_STRING,
		},
	}
}

// The vendor APIs this plugin knows about.
const (
	VendorNone   = "none"
	VendorHarbor = "harbor"
)

// Settings is this plugin's configuration, read from what Describe declared.
type Settings struct {
	Registry     string
	Repositories []string
	Username     string
	Password     string
	TagLimit     int
	Pinned       []string
	VendorAPI    string
	PlainHTTP    bool
	Namespace    string
}

// Scheme is what the registry is reached over.
func (s Settings) Scheme() string {
	if s.PlainHTTP {
		return "http"
	}
	return "https"
}

// ValidateConfig proves the registry answers and the credentials are accepted,
// so a bad token fails where it was entered rather than hours later.
func (s *Server) ValidateConfig(ctx context.Context, request *duskv1alpha1.ValidateConfigRequest) (*duskv1alpha1.ValidateConfigResponse, error) {
	settings, fieldErrors := readConfig(request.GetConfig())
	if len(fieldErrors) > 0 {
		return &duskv1alpha1.ValidateConfigResponse{
			Ok: false, Message: "that configuration is incomplete", FieldErrors: fieldErrors,
		}, nil
	}

	client := s.connect()(settings)
	if err := client.Reach(ctx, first(settings.Repositories)); err != nil {
		return &duskv1alpha1.ValidateConfigResponse{Ok: false, Message: err.Error()}, nil
	}

	repositories, err := client.Repositories(ctx, settings.Repositories)
	if err != nil {
		return &duskv1alpha1.ValidateConfigResponse{
			Ok:          false,
			Message:     err.Error(),
			FieldErrors: map[string]string{"repositories": err.Error()},
		}, nil
	}

	return &duskv1alpha1.ValidateConfigResponse{
		Ok:      true,
		Message: reached(settings.Registry, len(repositories)),
	}, nil
}

func reached(host string, repositories int) string {
	return "reached " + host + " and found " + strconv.Itoa(repositories) + " repositories"
}

// Ingest sends one complete batch and closes, so a call is one whole view the
// host can replace the last one with.
func (s *Server) Ingest(request *duskv1alpha1.IngestRequest, stream duskv1alpha1.PluginService_IngestServer) error {
	settings, fieldErrors := readConfig(request.GetConfig())
	if len(fieldErrors) > 0 {
		return status.Errorf(codes.InvalidArgument, "incomplete configuration: %v", fieldErrors)
	}

	batch, err := s.connect()(settings).Batch(stream.Context())
	if err != nil {
		return status.Error(codes.Unavailable, err.Error())
	}
	return stream.Send(&duskv1alpha1.IngestResponse{Batch: batch})
}

func readConfig(config *structpb.Struct) (Settings, map[string]string) {
	fields := config.GetFields()
	read := func(name string) string { return strings.TrimSpace(fields[name].GetStringValue()) }

	settings := Settings{
		Registry:     strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(read("registry"), "https://"), "http://"), "/"),
		Repositories: splitList(read("repositories")),
		Username:     read("username"),
		Password:     fields["password"].GetStringValue(),
		TagLimit:     whole(fields["tag_limit"], read("tag_limit")),
		Pinned:       splitList(read("pinned_tags")),
		VendorAPI:    read("vendor_api"),
		PlainHTTP:    fields["plain_http"].GetBoolValue(),
		Namespace:    read("namespace"),
	}
	if settings.Registry == "" {
		return settings, map[string]string{"registry": "name the registry this plugin observes"}
	}
	return settings, nil
}

// whole reads a number that may have arrived as one or as the string a form
// posted, because both shapes reach a plugin depending on who filled the field.
func whole(value *structpb.Value, text string) int {
	if number := value.GetNumberValue(); number > 0 {
		return int(number)
	}
	parsed, err := strconv.Atoi(text)
	if err != nil {
		return 0
	}
	return parsed
}

func splitList(value string) []string {
	var out []string
	for _, part := range strings.Split(value, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func first(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}
