# cheetah-go

```Go
import (
  "github.com/wsoltysiak-byte/cheetah/v3/cheetah-go/cheetah"
  "golang.org/x/oauth2"
)

const (
  token = "dummyToken"
  host  = "http://cheetah.company.tld"
)

func main() {
  // create an http client with oauth authentication.
  config := new(oauth2.Config)
  authenticator := config.Client(
    oauth2.NoContext,
    &oauth2.Token{
      AccessToken: token,
    },
  )

  // create the cheetah client with authenticator
  client := cheetah.NewClient(host, authenticator)

  // gets the current user
  user, err := client.Self()
  fmt.Println(user, err)

  // gets the named repository information
  repo, err := client.RepoLookup("cheetah-ci/cheetah")
  fmt.Println(repo, err)
}
```
