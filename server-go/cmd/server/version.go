package main

const serverVersion = "1.0.13"

func healthzPayload(postgresOK, redisOK bool) map[string]any {
	return map[string]any{
		"ok":       postgresOK && redisOK,
		"postgres": postgresOK,
		"redis":    redisOK,
		"version":  serverVersion,
	}
}
