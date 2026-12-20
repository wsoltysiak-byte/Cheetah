package main

import (
	"context"

	"dagger/cheetah-example/internal/dagger"
)

// CheetahExample checks, tests and builds the sample Go app.
type CheetahExample struct{}

// Check vets, tests and builds the sample Go app.
func (*CheetahExample) Check(ctx context.Context, source *dagger.Directory) (string, error) {
	checked := goSource(source).WithExec([]string{"go", "vet", "./..."})
	if _, err := build(test(checked)).Sync(ctx); err != nil {
		return "", err
	}
	return "Go checks passed", nil
}

// Test runs the sample Go app's tests.
func (*CheetahExample) Test(ctx context.Context, source *dagger.Directory) (string, error) {
	return test(goSource(source)).Stdout(ctx)
}

// Build returns the sample Go app's Linux binary.
func (*CheetahExample) Build(source *dagger.Directory) *dagger.File {
	return build(goSource(source)).File("/src/hello")
}

func goSource(source *dagger.Directory) *dagger.Container {
	return dag.Container().
		From("golang:1.26-alpine").
		WithDirectory("/src", source, dagger.ContainerWithDirectoryOpts{Include: []string{"go.mod", "*.go"}}).
		WithMountedCache("/root/.cache/go-build", dag.CacheVolume("cheetah-example-go-build")).
		WithWorkdir("/src")
}

func test(container *dagger.Container) *dagger.Container {
	return container.WithExec([]string{"go", "test", "./..."})
}

func build(container *dagger.Container) *dagger.Container {
	return container.WithEnvVariable("CGO_ENABLED", "0").WithExec([]string{"go", "build", "-trimpath", "-o", "hello", "."})
}
