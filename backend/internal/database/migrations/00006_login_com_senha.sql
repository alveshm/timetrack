-- Cadastro e login com e-mail e senha.
--
-- A senha fica só como hash argon2id (formato PHC, com o sal e os parâmetros
-- dentro do texto). Quem entra só pela conta Microsoft não tem senha.

-- +goose Up
ALTER TABLE users
    ADD COLUMN password_hash   text,
    -- Tentativas de senha erradas seguidas; zera no login certo.
    ADD COLUMN failed_logins   integer     NOT NULL DEFAULT 0,
    -- Depois de muitas tentativas erradas, o login por senha fica travado até aqui.
    ADD COLUMN locked_until    timestamptz;

-- +goose Down
ALTER TABLE users
    DROP COLUMN locked_until,
    DROP COLUMN failed_logins,
    DROP COLUMN password_hash;
