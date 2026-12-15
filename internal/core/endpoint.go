package core

import (
	"os"
	"strings"
)

// Env reads ANIMELIVE_<suffix> first, falling back to ANIRAKU_<suffix> for
// backward compatibility.
func Env(suffix string) string {
	return EnvOr("ANIMELIVE_"+suffix, "ANIRAKU_"+suffix)
}

// EnvOr returns the first non-empty trimmed environment variable among keys.
func EnvOr(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// AnilistGraphQLEndpoint returns the AniList GraphQL endpoint every provider
// resolves against. Defaults to https://graphql.anilist.co; override via
// ANIMELIVE_GRAPHQL_URL (or ANIRAKU_GRAPHQL_URL) to use a custom mirror.
func AnilistGraphQLEndpoint() string {
	if u := Env("GRAPHQL_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return "https://graphql.anilist.co"
}
