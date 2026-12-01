package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alveshm/timetrack/backend/internal/db"
)

// Erros do primeiro acesso que viram mensagem para a pessoa.
var (
	// ErrUserInactive: a pessoa foi desativada por um admin.
	ErrUserInactive = errors.New("pessoa desativada")
	// ErrEmailTaken: o e-mail já pertence a outra conta Microsoft na organização.
	ErrEmailTaken = errors.New("e-mail já usado por outra conta")
)

// Identity é o que o login prova sobre a pessoa.
type Identity struct {
	// TenantID é o "tid" do Entra ID (a empresa).
	TenantID string
	// ObjectID é o "oid" do Entra ID: estável, ao contrário do e-mail.
	ObjectID string
	Email    string
	Name     string
	// Role vem dos App Roles do Entra ID. Vazio mantém o papel que está no banco.
	Role string
}

// RoleFromClaims converte o claim "roles" do ID token (App Roles do registro
// de app) num papel. Valores reconhecidos, sem diferença de maiúsculas:
// "Admin" e "Manager". Sem claim, devolve vazio e o papel do banco fica.
func RoleFromClaims(roles []string) string {
	if len(roles) == 0 {
		return ""
	}
	role := RoleMember
	for _, r := range roles {
		switch strings.ToLower(r) {
		case "admin":
			return RoleAdmin
		case "manager":
			role = RoleManager
		}
	}
	return role
}

// provisioner cria ou atualiza a pessoa no login.
type provisioner struct {
	pool            *pgxpool.Pool
	orgName         string
	defaultTimezone string
}

// provision acha a pessoa pelo oid; se não existir, liga pelo e-mail a um
// cadastro feito por um admin ou cria uma nova (just-in-time). A primeira
// pessoa de uma organização vira admin.
func (p provisioner) provision(ctx context.Context, id Identity) (db.User, error) {
	if id.TenantID == "" || id.ObjectID == "" || id.Email == "" {
		return db.User{}, fmt.Errorf("identidade incompleta (tid, oid e e-mail são obrigatórios)")
	}
	if id.Name == "" {
		id.Name = id.Email
	}
	var role *string
	if id.Role != "" {
		role = &id.Role
	}

	var user db.User
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		update := func(u db.User) error {
			if !u.Active {
				return ErrUserInactive
			}
			var err error
			user, err = q.UpdateUserFromLogin(ctx, db.UpdateUserFromLoginParams{
				ID: u.ID, EntraObjectID: &id.ObjectID, Email: id.Email, Name: id.Name, Role: role,
			})
			return err
		}

		u, err := q.GetUserByEntraObjectID(ctx, &id.ObjectID)
		if err == nil {
			return update(u)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		org, err := q.EnsureOrganizationForTenant(ctx, db.EnsureOrganizationForTenantParams{
			Name: p.orgName, DefaultTimezone: p.defaultTimezone, EntraTenantID: &id.TenantID,
		})
		if err != nil {
			return err
		}
		if err := q.LockOrganization(ctx, org.ID.String()); err != nil {
			return err
		}

		u, err = q.GetUnlinkedUserByEmail(ctx, db.GetUnlinkedUserByEmailParams{OrganizationID: org.ID, Email: id.Email})
		if err == nil {
			return update(u)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		n, err := q.CountUsersInOrganization(ctx, org.ID)
		if err != nil {
			return err
		}
		newRole := id.Role
		if newRole == "" {
			newRole = RoleMember
		}
		if n == 0 {
			newRole = RoleAdmin
		}
		user, err = q.CreateUser(ctx, db.CreateUserParams{
			OrganizationID: org.ID,
			Email:          id.Email,
			Name:           id.Name,
			Timezone:       org.DefaultTimezone,
			Role:           newRole,
			EntraObjectID:  &id.ObjectID,
		})
		return err
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_org_email_key" {
		return db.User{}, ErrEmailTaken
	}
	if err != nil {
		return db.User{}, err
	}
	return user, nil
}
