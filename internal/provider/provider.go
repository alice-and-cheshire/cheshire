// Package provider is the shared vocabulary of model and speech providers: the errors by which
// their consumers (hub self-check, providers page) tell "not configured" from "model not in the
// server's list". The providers themselves are assembled by internal/providers (composition,
// cmd/ only); the hub needs only this package to classify an error (plan step 4).
// internal/providers and internal/agent/llm export the same values under their old names, and
// errors.Is works with either.
package provider

import "errors"

// ErrNotConfigured: the provider is not configured (providers.ErrNotConfigured).
var ErrNotConfigured = errors.New("provider not configured")

// ErrModelNotListed: the server is alive and accepted the key, but the model is not in its
// /models. Not every OpenAI-compatible server lists everything it can do, so this is a warning,
// not a failure: the caller decides (llm.ErrModelNotListed).
var ErrModelNotListed = errors.New("model is not listed by the server")
