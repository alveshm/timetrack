import { loginErrorMessage, loginHref } from "./session";

export function LoginPage({ error, returnTo }: { error?: string | null; returnTo: string }) {
  const message = loginErrorMessage(error ?? null);
  return (
    <section className="card login">
      <h2>Entrar</h2>
      <p className="muted">Use a sua conta Microsoft da empresa.</p>
      {message && (
        <p className="login-error" role="alert">
          {message}
        </p>
      )}
      <a className="button" href={loginHref(returnTo)}>
        Entrar com a conta Microsoft
      </a>
    </section>
  );
}
