import { Code, ConnectError } from "@connectrpc/connect";

import { useQuery } from "../../useQuery";
import { useClients } from "../../useSession";

// useSchedule shares its key with the Schedule tab and the Overview, so one
// request serves all three.
export function useSchedule(name: string) {
  const { schedules } = useClients();
  return useQuery(`schedule:${name}`, () =>
    schedules.getSchedule({ jobName: name }).then(
      (r) => r.schedule ?? null,
      (err: unknown) => {
        if (ConnectError.from(err).code === Code.NotFound) return null;
        throw err;
      },
    ),
  );
}
