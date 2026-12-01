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
	// ErrEmailTaken: o e-mail já pertence a outra conta na organização.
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

		org, err := p.organizationForTenant(ctx, q, id.TenantID)
		if err != nil {
			return err
		}

		u, err = q.GetUnlinkedUserByEmail(ctx, db.GetUnlinkedUserByEmailParams{OrganizationID: org.ID, Email: id.Email})
		if err == nil {
			return update(u)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}

		user, err = createUser(ctx, q, org, id.Email, id.Name, id.Role, &id.ObjectID)
		return err
	})
	if err != nil {
		return db.User{}, mapUniqueEmail(err)
	}
	return user, nil
}

// organizationForTenant acha a organização do tenant Microsoft. No primeiro
// login Microsoft, liga o tenant à organização padrão (se ela existe e ainda
// não tem tenant, por exemplo porque nasceu de um cadastro com senha) ou cria uma.
func (p provisioner) organizationForTenant(ctx context.Context, q *db.Queries, tenantID string) (db.Organization, error) {
	if err := q.LockOrganizations(ctx); err != nil {
		return db.Organization{}, err
	}
	org, err := q.GetOrganizationByEntraTenant(ctx, &tenantID)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return org, err
	}
	org, err = q.ClaimOrganizationForTenant(ctx, &tenantID)
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return org, err
	}
	return q.EnsureOrganizationForTenant(ctx, db.EnsureOrganizationForTenantParams{
		Name: p.orgName, DefaultTimezone: p.defaultTimezone, EntraTenantID: &tenantID,
	})
}

// signup cria uma conta com senha na organização padrão (criada se ainda não
// existe). Não liga a um cadastro existente com o mesmo e-mail: sem confirmar
// o e-mail, isso deixaria qualquer um tomar a conta de outra pessoa.
func (p provisioner) signup(ctx context.Context, email, name, passwordHash string) (db.User, error) {
	var user db.User
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		q := db.New(tx)
		if err := q.LockOrganizations(ctx); err != nil {
			return err
		}
		org, err := q.GetDefaultOrganization(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			org, err = q.CreateOrganization(ctx, db.CreateOrganizationParams{Name: p.orgName, DefaultTimezone: p.defaultTimezone})
		}
		if err != nil {
			return err
		}
		if user, err = createUser(ctx, q, org, email, name, "", nil); err != nil {
			return err
		}
		if err := q.SetPasswordHash(ctx, db.SetPasswordHashParams{ID: user.ID, PasswordHash: &passwordHash}); err != nil {
			return err
		}
		user.PasswordHash = &passwordHash
		return nil
	})
	if err != nil {
		return db.User{}, mapUniqueEmail(err)
	}
	return user, nil
}

// createUser cria a pessoa. A primeira da organização vira admin; as outras
// ficam com role (ou membro, se vazio).
func createUser(ctx context.Context, q *db.Queries, org db.Organization, email, name, role string, entraObjectID *string) (db.User, error) {
	n, err := q.CountUsersInOrganization(ctx, org.ID)
	if err != nil {
		return db.User{}, err
	}
	if role == "" {
		role = RoleMember
	}
	if n == 0 {
		role = RoleAdmin
	}
	return q.CreateUser(ctx, db.CreateUserParams{
		OrganizationID: org.ID,
		Email:          email,
		Name:           name,
		Timezone:       org.DefaultTimezone,
		Role:           role,
		EntraObjectID:  entraObjectID,
	})
}

func mapUniqueEmail(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "users_org_email_key" {
		return ErrEmailTaken
	}
	return err
}
