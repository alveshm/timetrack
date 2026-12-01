import { useEffect, useState, type MouseEvent } from "react";

/**
 * Navegação mínima pelo caminho da URL, sem biblioteca de rotas. O nginx e o
 * Vite já devolvem o index.html para qualquer caminho da SPA.
 */
export function usePath() {
  const [path, setPath] = useState(() => window.location.pathname);
  useEffect(() => {
    const onPop = () => setPath(window.location.pathname);
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);
  return path;
}

/** Vai para outro caminho da SPA sem recarregar a página. */
export function navigate(to: string) {
  window.history.pushState(null, "", to);
  window.dispatchEvent(new PopStateEvent("popstate"));
}

/** onClick de um link interno: deixa ctrl/cmd-clique abrir em outra aba. */
export function linkHandler(to: string) {
  return (e: MouseEvent<HTMLAnchorElement>) => {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    navigate(to);
  };
}
