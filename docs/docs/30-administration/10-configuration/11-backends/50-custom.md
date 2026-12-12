# Custom

If none of our backends fit your use case, you can write your own. To do this, implement the interface `“github.com/wsoltysiak-byte/cheetah/cheetah/cheetah/v3/pipeline/backend/types”.backend` and create a custom agent that uses your backend:

```go
package main

import (
  "github.com/wsoltysiak-byte/cheetah/v3/cmd/agent/core"
  backendTypes "github.com/wsoltysiak-byte/cheetah/v3/pipeline/backend/types"
)

func main() {
  core.RunAgent([]backendTypes.Backend{
    yourBackend,
  })
}
```
