package serve

import (
	"context"
	"fmt"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	duskv1alpha1 "github.com/NerdsWhoFish/dusk-plugin-sdk/gen/dusk/v1alpha1"

	"github.com/NerdsWhoFish/dusk-plugin-oci/pkg/registry"
)

// The actions this plugin offers. Both are reads, and both exist because the
// catalog deliberately carries a few tags out of thousands: see adr/0003.
const (
	ActionListTags   = "list_tags"
	ActionInspectTag = "inspect_tag"
)

// listCap keeps one answer to a size a human and an agent can both read. A
// repository with 1385 tags is real and returning all of them helps nobody.
const listCap = 200

func actions() []*duskv1alpha1.ActionDescriptor {
	list, _ := structpb.NewStruct(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"contains": map[string]any{
				"type":        "string",
				"description": "Only tags containing this. Empty means all of them",
			},
		},
	})

	inspect, _ := structpb.NewStruct(map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tag": map[string]any{
				"type":        "string",
				"description": "The tag to read, which need not be one the catalog carries",
			},
		},
		"required": []any{"tag"},
	})

	return []*duskv1alpha1.ActionDescriptor{
		{
			Name:           ActionListTags,
			Description:    "List every tag this image has in the registry, including the ones the catalog does not carry.",
			Class:          duskv1alpha1.ActionClass_ACTION_CLASS_READ_ONLY,
			AppliesToKinds: []string{registry.KindImage},
			ParamsSchema:   list,
		},
		{
			Name:           ActionInspectTag,
			Description:    "Read one tag in full: what it points at, the platforms it was built for, and how much it weighs.",
			Class:          duskv1alpha1.ActionClass_ACTION_CLASS_READ_ONLY,
			AppliesToKinds: []string{registry.KindImage},
			ParamsSchema:   inspect,
		},
	}
}

// DryRun answers for both actions. Previewing a read is honest rather than
// useful, and saying so beats claiming it cannot be previewed.
func (s *Server) DryRun(ctx context.Context, request *duskv1alpha1.DryRunRequest) (*duskv1alpha1.DryRunResponse, error) {
	client, err := s.registry(request.GetConfig())
	if err != nil {
		return &duskv1alpha1.DryRunResponse{Supported: false, Summary: err.Error()}, nil
	}

	switch request.GetAction() {
	case ActionListTags, ActionInspectTag:
	default:
		return &duskv1alpha1.DryRunResponse{
			Supported: false,
			Summary:   fmt.Sprintf("this plugin has no action named %q", request.GetAction()),
		}, nil
	}

	repository, err := client.Find(ctx, request.GetRef())
	if err != nil {
		return &duskv1alpha1.DryRunResponse{Supported: true, Summary: err.Error()}, nil
	}

	if request.GetAction() == ActionInspectTag {
		tag := text(request.GetParams(), "tag")
		return preview(fmt.Sprintf("read %s/%s:%s. Nothing changes", client.Host, repository, tag)), nil
	}
	return preview(fmt.Sprintf("list the tags of %s/%s. Nothing changes", client.Host, repository)), nil
}

func preview(summary string) *duskv1alpha1.DryRunResponse {
	return &duskv1alpha1.DryRunResponse{Supported: true, Summary: summary}
}

// Invoke runs one action against the registry the host resolved, which is the
// one the target actually lives in.
func (s *Server) Invoke(ctx context.Context, request *duskv1alpha1.InvokeRequest) (*duskv1alpha1.InvokeResponse, error) {
	client, err := s.registry(request.GetConfig())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}

	repository, err := client.Find(ctx, request.GetRef())
	if err != nil {
		return refused(err), nil
	}

	switch request.GetAction() {
	case ActionListTags:
		return listTags(ctx, client, repository, text(request.GetParams(), "contains"))

	case ActionInspectTag:
		return inspectTag(ctx, client, repository, text(request.GetParams(), "tag"))
	}

	return nil, status.Errorf(codes.NotFound, "this plugin has no action named %q", request.GetAction())
}

func listTags(ctx context.Context, client *registry.Client, repository, contains string) (*duskv1alpha1.InvokeResponse, error) {
	tags, err := client.Tags(ctx, repository)
	if err != nil {
		return refused(err), nil
	}

	matched := make([]any, 0, len(tags))
	for _, tag := range tags {
		if contains == "" || strings.Contains(tag, contains) {
			matched = append(matched, tag)
		}
	}

	shown := matched
	if len(shown) > listCap {
		shown = shown[:listCap]
	}

	return &duskv1alpha1.InvokeResponse{
		Done: true, Ok: true,
		Message: fmt.Sprintf("%s/%s has %d tags, %d of them shown",
			client.Host, repository, len(matched), len(shown)),
		Detail: detail(map[string]any{
			"repository": repository,
			"total":      float64(len(matched)),
			"tags":       shown,
		}),
	}, nil
}

func inspectTag(ctx context.Context, client *registry.Client, repository, name string) (*duskv1alpha1.InvokeResponse, error) {
	if name == "" {
		return refused(fmt.Errorf("no tag was named, and a repository has more than one")), nil
	}

	tag, err := client.InspectTag(ctx, repository, name)
	if err != nil {
		return refused(err), nil
	}

	fields := map[string]any{
		"reference": fmt.Sprintf("%s/%s:%s", client.Host, repository, name),
		"digest":    tag.Digest,
		"artifact":  tag.Kind,
		"attested":  tag.Attested,
		"platforms": strings.Join(tag.Platforms, ", "),
	}
	if tag.Size > 0 {
		fields["size"] = registry.Human(tag.Size)
	}

	said := fmt.Sprintf("%s/%s:%s is %s", client.Host, repository, name, tag.Digest)
	if len(tag.Platforms) > 0 {
		said += ", built for " + strings.Join(tag.Platforms, " and ")
	}

	return &duskv1alpha1.InvokeResponse{
		Done: true, Ok: true, Message: said, Detail: detail(fields),
	}, nil
}

func (s *Server) Status(context.Context, *duskv1alpha1.StatusRequest) (*duskv1alpha1.StatusResponse, error) {
	return nil, status.Error(codes.Unimplemented,
		"this plugin only reads, and a read has returned by the time it answers")
}

// registry opens the registry an invocation names, which is the instance that
// observed the target rather than whichever was configured first.
func (s *Server) registry(config *structpb.Struct) (*registry.Client, error) {
	settings, fieldErrors := readConfig(config)
	if len(fieldErrors) > 0 {
		return nil, fmt.Errorf("incomplete configuration: %v", fieldErrors)
	}
	return s.connect()(settings), nil
}

// refused answers rather than erroring. A tag that is not there is a fact about
// what was asked for, and the registry's own message names which.
func refused(err error) *duskv1alpha1.InvokeResponse {
	return &duskv1alpha1.InvokeResponse{Done: true, Ok: false, Message: err.Error()}
}

func text(params *structpb.Struct, name string) string {
	return strings.TrimSpace(params.GetFields()[name].GetStringValue())
}

func detail(fields map[string]any) *structpb.Struct {
	built, err := structpb.NewStruct(fields)
	if err != nil {
		return nil
	}
	return built
}
