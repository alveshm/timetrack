import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useId, useState, type FormEvent } from "react";
import {
  SESSION_QUERY_KEY,
  fetchMethods,
  loginErrorMessage,
  loginHref,
  passwordLogin,
  signup,
  type AuthMethods,
} from "./session";

type Mode = "login" | "signup";

export function LoginPage({
  error,
  returnTo,
  fetchImpl,
}: {
  error?: string | null;
  returnTo: string;
  fetchImpl?: typeof fetch;
}) {
  const methods = useQuery({ queryKey: ["auth-methods"], queryFn: () => fetchMethods(fetchImpl), retry: false });
  const [mode, setMode] = useState<Mode>("login");
  const redirectMessage = loginErrorMessage(error ?? null);

  if (methods.isPending) {
    return <section className="card">Carregando…</section>;
  }
  if (methods.error) {
    return (
      <section className="card card-error" role="alert">
        Não foi possível falar com a API: {methods.error.message}
      </section>
    );
  }

  const m = methods.data;
  const showSignup = m.signup && mode === "signup";
  return (
    <section className="card login">
      <h2>{showSignup ? "Criar conta" : "Entrar"}</h2>
      {redirectMessage && (
        <p className="login-error" role="alert">
          {redirectMessage}
        </p>
      )}
      {m.password &&
        (showSignup ? <SignupForm methods={m} fetchImpl={fetchImpl} /> : <PasswordForm fetchImpl={fetchImpl} />)}
      {m.signup && (
        <p className="muted">
          {showSignup ? "Já tem conta? " : "Ainda não tem conta? "}
          <button type="button" className="link" onClick={() => setMode(showSignup ? "login" : "signup")}>
            {showSignup ? "Entrar" : "Criar conta"}
          </button>
        </p>
      )}
      {m.microsoft && (
        <>
          {m.password && <p className="divider">ou</p>}
          <a className="button button-secondary" href={loginHref(returnTo)}>
            Entrar com a conta Microsoft
          </a>
        </>
      )}
    </section>
  );
}

/** Depois de entrar, a sessão é lida de novo e o App troca a tela de login pelo sistema. */
function useSignedIn() {
  const queryClient = useQueryClient();
  return () => queryClient.invalidateQueries({ queryKey: SESSION_QUERY_KEY });
}

function PasswordForm({ fetchImpl }: { fetchImpl?: typeof fetch }) {
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const onSuccess = useSignedIn();
  const login = useMutation({ mutationFn: () => passwordLogin(email, password, fetchImpl), onSuccess });

  function submit(e: FormEvent) {
    e.preventDefault();
    login.mutate();
  }

  return (
    <form className="login-form" onSubmit={submit}>
      <label>
        E-mail
        <input type="email" autoComplete="username" required value={email} onChange={(e) => setEmail(e.target.value)} />
      </label>
      <label>
        Senha
        <input
          type="password"
          autoComplete="current-password"
          required
          value={password}
          onChange={(e) => setPassword(e.target.value)}
        />
      </label>
      {login.error && (
        <p className="login-error" role="alert">
          {login.error.message}
        </p>
      )}
      <button type="submit" className="button" disabled={login.isPending}>
        {login.isPending ? "Entrando…" : "Entrar"}
      </button>
    </form>
  );
}

function SignupForm({ methods, fetchImpl }: { methods: AuthMethods; fetchImpl?: typeof fetch }) {
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const onSuccess = useSignedIn();
  const create = useMutation({ mutationFn: () => signup(name, email, password, fetchImpl), onSuccess });
  const emailHint = useId();
  const passwordHint = useId();

  function submit(e: FormEvent) {
    e.preventDefault();
    create.mutate();
  }

  return (
    <form className="login-form" onSubmit={submit}>
      <label>
        Nome
        <input autoComplete="name" required value={name} onChange={(e) => setName(e.target.value)} />
      </label>
      <label>
        E-mail
        <input
          type="email"
          autoComplete="email"
          required
          aria-describedby={methods.signupDomains.length > 0 ? emailHint : undefined}
          value={email}
          onChange={(e) => setEmail(e.target.value)}
        />
      </label>
      {methods.signupDomains.length > 0 && (
        <span id={emailHint} className="hint">
          Use o seu e-mail {methods.signupDomains.map((d) => `@${d}`).join(" ou ")}
        </span>
      )}
      <label>
        Senha
        <input
          type="password"
          autoComplete="new-password"
          required
          minLength={8}
          aria-describedby={passwordHint}
          value={password}
          onChange={(e) => setPassword(e.target.value)}
        />
      </label>
      <span id={passwordHint} className="hint">
        Pelo menos 8 caracteres
      </span>
      {create.error && (
        <p className="login-error" role="alert">
          {create.error.message}
        </p>
      )}
      <button type="submit" className="button" disabled={create.isPending}>
        {create.isPending ? "Criando…" : "Criar conta"}
      </button>
    </form>
  );
}
