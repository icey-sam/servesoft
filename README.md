# Servesoft

`servesoft` is a lightweight, robust, and production-ready Go toolkit designed for building modular web services, REST APIs, and database-driven applications. It provides clean abstractions for HTTP routing & networking, JWT-based authentication (including 2FA workflows), rate limiting, IP whitelisting, declarative database querying, and automated multi-tenant database migrations.

---

## Features

- **Networking & Middleware (`network`)**:
  - Built-in secure middlewares: JWT Authentication (with support for primary and 2FA tokens), Secret Key verification (`Secret-Key` header), IP Whitelisting, and a thread-safe token bucket Rate Limiter supporting custom keys, client eviction, temporary blocks, and standard headers (`X-RateLimit-*`, `Retry-After`).
  - Trusted proxy resolution (`X-Forwarded-For` verification against configured CIDRs / proxies).
  - Request logging and middleware chaining (`ChainedMiddleware`).
  - Standardized JSON responses (`RespondOk`, `RespondCreated`, `RespondBadRequest`, `RespondUnauthorized`, `RespondForbidden`, `RespondTooManyRequests`, `RespondInternalServerError`, etc.).

- **Database Abstraction & Fluent Query Builder (`db`)**:
  - Unified query builder (`Completer`) supporting MySQL and PostgreSQL.
  - Fluent method chaining for `Select`, `Where`, `Or`, `Not`, `In`, `Order`, `Take` (LIMIT), `Skip` (OFFSET), `Count`, and `Exists`.
  - Transaction-safe helpers (`TxOneCtx`, `TxManyCtx`, `TxApplyCtx`, `TxInsertCtx`, `TxInsertManyCtx`, etc.).
  - Automatic injection of default primary keys and timestamps.

- **Automated Schema Migrations (`db`)**:
  - Struct-to-column reflection supporting field tags (`db:"not_null;unique;default:...;check:..."`, `fk:"..."`, and `json:"-"`).
  - Automated migration file generation and execution (`MigrateUp`, `MigrateDown`, `MigrateSeveralDbs`).

- **Utilities (`utility`)**:
  - Reflection-based struct-to-map and map-to-struct mapping utilities (`ToMap`, `ToStruct`, `ToMapArray`, `ToStructArray`, `Validate`).

---

## Installation

```bash
go get github.com/icey-sam/servesoft/v2
```

---

## Quick Start Guide

### 1. Setting Up HTTP Networking & Middlewares

```go
package main

import (
	"log"
	"net/http"
	"time"

	"github.com/icey-sam/servesoft/v2/network"
)

type MyClaims struct {
	UserID int64  `json:"user_id"`
	Role   string `json:"role"`
}

func main() {
	mux := http.NewServeMux()

	// Configure network handler & default security middlewares
	netCfg := network.NetworkConfig{
		JwtSecret:     "your-secure-jwt-secret-key",
		Jwt2FASecret:  "your-secure-2fa-secret-key",
		AppSecret:     "your-app-secret-key",
		Whitelist:     "127.0.0.1, 192.168.1.50",
		RequestsLimit: 100,
		Window:        time.Minute,
		BlockDuration: 5 * time.Minute,
	}

	netHandler, err := network.NewDefault[MyClaims](mux, netCfg)
	if err != nil {
		log.Fatalf("failed to initialize network: %v", err)
	}

	// Protected endpoint with chained middlewares
	mux.HandleFunc("GET /api/profile", network.ChainedMiddleware(
		func(w http.ResponseWriter, r *http.Request) {
			claims, ok := network.ClaimsFromContext[MyClaims](r)
			if !ok {
				network.Responses{}.RespondUnauthorized(w, r)
				return
			}
			network.Responses{}.RespondOk(w, r, claims.Data)
		},
		netHandler.Middlewares["auth"],
		netHandler.Middlewares["general"],
		netHandler.Middlewares["rateLimiter"],
		netHandler.Middlewares["logging"],
	))

	log.Println("Server running on :8080...")
	if err := http.ListenAndServe(":8080", mux); err != nil {
		log.Fatal(err)
	}
}
```

---

### 2. Issuing and Parsing JWT Tokens

```go
package main

import (
	"fmt"
	"github.com/icey-sam/servesoft/v2/network"
)

type UserPayload struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
}

func main() {
	secret := "my-secret-key"

	// Generate a token expiring in 1 hour (3600 seconds)
	claims, tokenString, err := network.GenerateToken(
		UserPayload{ID: 42, Email: "user@example.com"},
		3600,
		secret,
	)
	if err != nil {
		panic(err)
	}
	fmt.Println("Token:", tokenString)

	// Parse and verify token
	parsedClaims, err := network.ParseToken[UserPayload](tokenString, secret)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Authenticated User ID: %d\n", parsedClaims.Data.ID)
}
```

---

### 3. Database Querying with the Fluent Query Builder

```go
package main

import (
	"context"
	"database/sql"
	"fmt"

	_ "github.com/go-sql-driver/mysql"
	"github.com/icey-sam/servesoft/v2/db"
)

type User struct {
	Id    int64  `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
	Role  string `json:"role"`
}

func main() {
	sqlDB, err := db.New("mysql", "root:password@tcp(127.0.0.1:3306)/mydb?parseTime=true")
	if err != nil {
		panic(err)
	}
	defer sqlDB.Close()

	query := db.Query{
		Conn:    sqlDB,
		Dialect: db.DialectMySQL,
	}

	ctx := context.Background()

	// 1. Insert a record
	newUser := User{Name: "Alice", Email: "alice@example.com", Role: "admin"}
	lastID, err := query.InsertCtx(ctx, newUser)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Inserted user with ID: %d\n", lastID)

	// 2. Query one record
	var user User
	err = query.Find(User{}).
		Where(map[string]any{"id": lastID}).
		OneCtx(ctx, &user)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Found User: %+v\n", user)

	// 3. Query multiple records with ordering and limits
	var users []User
	err = query.Find(User{}).
		Where(map[string]any{"role": "admin"}).
		Order("id", db.DESC).
		Take(10).
		ManyCtx(ctx, &users)
	if err != nil {
		panic(err)
	}
	fmt.Printf("Admin Users: %+v\n", users)

	// 4. Update record
	err = query.Update(User{}).
		Set(map[string]any{"role": "superadmin"}).
		Where(map[string]any{"id": lastID}).
		ApplyCtx(ctx)
	if err != nil {
		panic(err)
	}
}
```

---

### 4. Automated Migrations & Struct Constraints

Define structs with `db` tags to automatically manage database schemas and constraints:

```go
package main

import (
	"context"
	"time"

	"github.com/icey-sam/servesoft/v2/db"
)

type Account struct {
	Id        int64     `json:"id" db:"not_null;unique"`
	Email     string    `json:"email" db:"not_null;unique"`
	Role      string    `json:"role" db:"not_null;default:'member';check:role IN ('admin', 'member')"`
	CreatedAt time.Time `json:"created_at" db:"not_null;default:NOW()"`
}
```

---

## Standardized Responses (`network.Responses`)

`servesoft` provides a `Responses` struct helper for returning clean, uniform JSON payloads (`{"success": bool, "message": string, "data": any}`):

- **Success Responses**: `RespondOk`, `RespondCreated`, `RespondAccepted`, `RespondUpdated`, `RespondDeleted`
- **Client Errors (4xx)**: `RespondBadRequest`, `RespondUnauthorized`, `RespondForbidden`, `RespondTooManyRequests`, `RespondMethodNotAllowed`
- **Server Errors (5xx)**: `RespondInternalServerError`, `RespondBadGateway`, `RespondServiceUnavailable`, `RespondGatewayTimeout`

---

## License

This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.
