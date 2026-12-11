import { useQuery } from "@tanstack/react-query";
import type { ApiClient } from "@timetrack/api-client";

/** Atividades internas ativas da organização (para lançar ou dar play sem issue). */
export function useActivities(api: ApiClient) {
  return useQuery({
    queryKey: ["activities", "active"],
    queryFn: async () => {
      const { data } = await api.GET("/activities");
      return data?.items.filter((a) => a.active) ?? [];
    },
    staleTime: 5 * 60_000,
  });
}
