package templates

var CHALLENGE_CONFIG_FILE_TEMPLATE string = `# Beast challenge configuration. Replace the example metadata before deployment.
[author]
name = {{printf "%q" .Author.Name}}
email = {{printf "%q" .Author.Email}}

[challenge.metadata]
name = {{printf "%q" .Challenge.Metadata.Name}}
type = {{printf "%q" .Challenge.Metadata.Type}}
dynamicFlag = {{.Challenge.Metadata.DynamicFlag}}
flag = {{printf "%q" .Challenge.Metadata.Flag}}
difficulty = {{printf "%q" .Challenge.Metadata.Difficulty}}
points = {{.Challenge.Metadata.Points}}
maxAttemptLimit = 0
tags = []
assets = []
additionalLinks = []

[challenge.env]
static_dir = {{printf "%q" .Challenge.Env.StaticContentDir}}

[resource]
# Omitted limits inherit the administrator-defined global defaults.
`
