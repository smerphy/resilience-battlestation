package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/configservice"
)

// awsConfigSettings is the stored configuration of an AWS Config connector.
type awsConfigSettings struct {
	// Region is where AWS Config, or its aggregator, is queried.
	Region string `json:"region"`
	// Aggregator names a configuration aggregator, to cover every account and
	// region it collects. Without it only the caller's account and region are read.
	Aggregator string `json:"aggregator"`
	// TagAttributes are tag keys copied onto entities. Other tags are ignored
	// so that tag churn does not create new versions.
	TagAttributes []string `json:"tag_attributes"`
	// Endpoint overrides the service endpoint, for private endpoints and tests.
	Endpoint string `json:"endpoint"`
}

// awsResourceKinds maps the AWS resource types read to entity kinds.
var awsResourceKinds = map[string]string{
	"AWS::EC2::Instance":                        "compute",
	"AWS::EKS::Cluster":                         "compute",
	"AWS::ECS::Cluster":                         "compute",
	"AWS::Lambda::Function":                     "application",
	"AWS::RDS::DBInstance":                      "datastore",
	"AWS::RDS::DBCluster":                       "datastore",
	"AWS::DynamoDB::Table":                      "datastore",
	"AWS::S3::Bucket":                           "datastore",
	"AWS::ElastiCache::ReplicationGroup":        "datastore",
	"AWS::ElasticLoadBalancingV2::LoadBalancer": "network_device",
	"AWS::EC2::VPC":                             "network_segment",
}

const (
	awsProviderID    = "aws"
	awsMaxPages      = 1000
	awsQueryPageSize = 100
)

// configQuerier is the part of the AWS Config client the connector uses.
type configQuerier interface {
	SelectResourceConfig(context.Context, *configservice.SelectResourceConfigInput, ...func(*configservice.Options)) (*configservice.SelectResourceConfigOutput, error)
	SelectAggregateResourceConfig(context.Context, *configservice.SelectAggregateResourceConfigInput, ...func(*configservice.Options)) (*configservice.SelectAggregateResourceConfigOutput, error)
}

// awsConfig reads the resource inventory that AWS Config records. Each
// resource runs on its region, and each region is supplied by AWS, so that
// regional and provider concentration show up in the graph.
type awsConfig struct {
	settings awsConfigSettings
	// client is built on first use so that a definition can be validated
	// without credentials.
	client configQuerier
}

func newAWSConfig(raw json.RawMessage) (*awsConfig, error) {
	var settings awsConfigSettings
	if err := decodeConfig(raw, &settings); err != nil {
		return nil, err
	}
	if settings.Region == "" {
		return nil, errors.New("aws_config: region is required")
	}
	return &awsConfig{settings: settings}, nil
}

type awsResource struct {
	ResourceID       string `json:"resourceId"`
	ResourceType     string `json:"resourceType"`
	ResourceName     string `json:"resourceName"`
	ARN              string `json:"arn"`
	AccountID        string `json:"accountId"`
	Region           string `json:"awsRegion"`
	AvailabilityZone string `json:"availabilityZone"`
	Tags             []struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	} `json:"tags"`
	Relationships []struct {
		Name         string `json:"relationshipName"`
		ResourceID   string `json:"resourceId"`
		ResourceType string `json:"resourceType"`
	} `json:"relationships"`
}

// externalID is unique across accounts and regions without relying on the ARN,
// which AWS Config does not record for every resource type.
func awsExternalID(account, region, resourceType, resourceID string) string {
	return strings.Join([]string{account, region, resourceType, resourceID}, "/")
}

func (a *awsConfig) Discover(ctx context.Context) (Snapshot, error) {
	if a.client == nil {
		cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(a.settings.Region))
		if err != nil {
			return Snapshot{}, fmt.Errorf("aws_config: load credentials: %w", err)
		}
		a.client = configservice.NewFromConfig(cfg, func(o *configservice.Options) {
			if a.settings.Endpoint != "" {
				o.BaseEndpoint = aws.String(a.settings.Endpoint)
			}
		})
	}

	types := make([]string, 0, len(awsResourceKinds))
	for t := range awsResourceKinds {
		types = append(types, "'"+t+"'")
	}
	sort.Strings(types)
	expression := "SELECT resourceId, resourceType, resourceName, arn, accountId, awsRegion, availabilityZone, tags, relationships" +
		" WHERE resourceType IN (" + strings.Join(types, ", ") + ")"

	resources, err := a.query(ctx, expression)
	if err != nil {
		return Snapshot{}, err
	}

	var snap Snapshot
	regions := map[string]bool{}
	for _, r := range resources {
		kind, ok := awsResourceKinds[r.ResourceType]
		if !ok || r.ResourceID == "" {
			continue
		}
		id := awsExternalID(r.AccountID, r.Region, r.ResourceType, r.ResourceID)
		tags := make(map[string]string, len(r.Tags))
		for _, tag := range r.Tags {
			tags[tag.Key] = tag.Value
		}
		name := r.ResourceName
		if name == "" {
			name = tags["Name"]
		}
		if name == "" {
			name = r.ResourceID
		}
		attrs := map[string]any{"resource_type": r.ResourceType, "account_id": r.AccountID, "region": r.Region}
		if r.ARN != "" {
			attrs["arn"] = r.ARN
		}
		if r.AvailabilityZone != "" && r.AvailabilityZone != "Not Applicable" && r.AvailabilityZone != "Regional" {
			attrs["availability_zone"] = r.AvailabilityZone
		}
		for _, key := range a.settings.TagAttributes {
			if value, ok := tags[key]; ok {
				attrs["tag:"+key] = value
			}
		}
		snap.Entities = append(snap.Entities, ObservedEntity{ExternalID: id, Kind: kind, Name: name, Attributes: attrs})

		if r.Region != "" && r.Region != "global" {
			regions[r.Region] = true
			snap.Relationships = append(snap.Relationships, ObservedRelationship{Type: "runs_on", Source: id, Target: "region/" + r.Region})
		}
		for _, rel := range r.Relationships {
			// Containment is the only relationship AWS Config records that is
			// reliably a dependency.
			if !strings.HasPrefix(rel.Name, "Is contained in") {
				continue
			}
			if _, known := awsResourceKinds[rel.ResourceType]; known && rel.ResourceID != "" {
				snap.Relationships = append(snap.Relationships, ObservedRelationship{
					Type: "runs_on", Source: id, Target: awsExternalID(r.AccountID, r.Region, rel.ResourceType, rel.ResourceID),
				})
			}
		}
	}

	if len(regions) > 0 {
		snap.Entities = append(snap.Entities, ObservedEntity{
			ExternalID: awsProviderID, Kind: "third_party", Name: "Amazon Web Services", Attributes: map[string]any{},
		})
	}
	for region := range regions {
		snap.Entities = append(snap.Entities, ObservedEntity{
			ExternalID: "region/" + region, Kind: "facility", Name: "AWS region " + region,
			Attributes: map[string]any{"region": region},
		})
		snap.Relationships = append(snap.Relationships, ObservedRelationship{Type: "supplied_by", Source: "region/" + region, Target: awsProviderID})
	}
	return snap, nil
}

func (a *awsConfig) query(ctx context.Context, expression string) ([]awsResource, error) {
	var resources []awsResource
	var next *string
	for page := 0; page < awsMaxPages; page++ {
		var results []string
		if a.settings.Aggregator != "" {
			out, err := a.client.SelectAggregateResourceConfig(ctx, &configservice.SelectAggregateResourceConfigInput{
				ConfigurationAggregatorName: aws.String(a.settings.Aggregator),
				Expression:                  aws.String(expression), Limit: awsQueryPageSize, NextToken: next,
			})
			if err != nil {
				return nil, fmt.Errorf("aws_config: query aggregator: %w", err)
			}
			results, next = out.Results, out.NextToken
		} else {
			out, err := a.client.SelectResourceConfig(ctx, &configservice.SelectResourceConfigInput{
				Expression: aws.String(expression), Limit: awsQueryPageSize, NextToken: next,
			})
			if err != nil {
				return nil, fmt.Errorf("aws_config: query: %w", err)
			}
			results, next = out.Results, out.NextToken
		}
		for _, raw := range results {
			var r awsResource
			if err := json.Unmarshal([]byte(raw), &r); err != nil {
				return nil, fmt.Errorf("aws_config: decode result: %w", err)
			}
			resources = append(resources, r)
		}
		if next == nil || *next == "" {
			return resources, nil
		}
	}
	return nil, errors.New("aws_config: inventory has more pages than the connector will read")
}
