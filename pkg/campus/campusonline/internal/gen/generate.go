// Package gen holds the CAMPUSonline clients generated from ../../spec. Only the
// operations the adapter calls are generated; add one to the matching cfg.yaml.
package gen

// Run by version rather than as a go.mod tool: the generator's dependencies would
// otherwise raise the main module's golang.org/x versions.
//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0 -config course/cfg.yaml ../../spec/course.yaml
//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0 -config appointment/cfg.yaml ../../spec/appointment.yaml
//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0 -config account/cfg.yaml ../../spec/account.yaml
//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0 -config facilities/cfg.yaml ../../spec/facilities.yaml
//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0 -config org/cfg.yaml ../../spec/org.yaml
