module github.com/loop-exchange-protocol/go-provider-git

go 1.22

require github.com/loop-exchange-protocol/go-sdk v0.0.0

require (
	github.com/sabhiram/go-gitignore v0.0.0-20210923224102-525f6e181f06 // indirect
	golang.org/x/sys v0.28.0 // indirect
	golang.org/x/term v0.27.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace github.com/loop-exchange-protocol/go-sdk => ../go-sdk
