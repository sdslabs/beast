package templates

var CHALLENGE_CONFIG_FILE_TEMPLATE string = `# This is a sample challenge configuration file.
[author]
name      = "{{.Author.Name}}"                     # Required: Name of the challenge creator
email     = "{{.Author.Email}}"                    # Required: Email for contact
ssh_key   = "{{.Author.SSHKey}}"                   # Required: Public SSH key for the challenge author

[challenge.metadata]
name            = "{{.Challenge.Metadata.Name}}"         # Required: Name of the challenge, should match directory name
type            = "{{.Challenge.Metadata.Type}}"         # Required: Type of challenge -> [bare web static service]
dynamicFlag     = {{.Challenge.Metadata.DynamicFlag}}    # Dynamic flag or not -> [true/false]
flag            = "{{.Challenge.Metadata.Flag}}"         # Challenge flag if dynamicFlag is false
difficulty      = "{{.Challenge.Metadata.Difficulty}}"   # Specify the difficulty of the challenge
description     = "{{.Challenge.Metadata.Description}}"  # Challenge description
points          = {{.Challenge.Metadata.Points}}         # Points awarded for solving

[challenge.env]
docker_context   = "{{.Challenge.Env.DockerCtx}}"        # Required (unless docker_compose or static): Relative path to Dockerfile
# docker_compose = "docker-compose.yml"                  # Alternative to docker_context for multi-container challenges
ports            = [10000]                               # Required (unless docker_compose or static): Ports to expose for the challenge
static_dir       = "{{.Challenge.Env.StaticContentDir}}" # Static directory to be served for the challenge
`
