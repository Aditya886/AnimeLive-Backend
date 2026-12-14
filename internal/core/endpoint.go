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

// AnilistGraphQLEndpoint returns the AniList bridge every provider resolves
// against. Default is the public mirror (graphql.aniraku.tech); a VPS that
// self-hosts the mirror next to the backend overrides it via
// ANIMELIVE_GRAPHQL_URL (or ANIRAKU_GRAPHQL_URL), turning every internal AniList
// call into a same-host hop.
func AnilistGraphQLEndpoint() string {
	if u := Env("GRAPHQL_URL"); u != "" {
		return strings.TrimRight(u, "/")
	}
	return "https://graphql.aniraku.tech"
}
