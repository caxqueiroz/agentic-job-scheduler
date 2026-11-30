import { Alert, Heading, List, Text } from "@chakra-ui/react";

import { formatInZone } from "../../format";
import type { JobSchedule } from "../../gen/ajs/v1/schedule_pb";
import { Section } from "../../ui/Section";

// ScheduleSection shows the job's current schedule: its rule, the next
// runs in the schedule's own time zone, and the calendar's coverage warning.
export function ScheduleSection({ schedule }: { schedule: JobSchedule }) {
  return (
    <Section title="Schedule">
      <Text>{schedule.description}</Text>
      {schedule.paused && (
        <Text color="fg.muted">Paused{schedule.pauseNote ? `: ${schedule.pauseNote}` : ""}</Text>
      )}
      {schedule.coverageWarning && (
        <Alert.Root status="warning" role="alert" my="2">
          <Alert.Indicator />
          <Alert.Content>
            <Alert.Description>{schedule.coverageWarning}</Alert.Description>
          </Alert.Content>
        </Alert.Root>
      )}
      {schedule.nextRunTimesUnavailable ? (
        <Text color="fg.muted">Next runs unavailable: the scheduler could not be asked.</Text>
      ) : schedule.nextRunTimes.length === 0 ? (
        <Text color="fg.muted">No runs in the next 13 months.</Text>
      ) : (
        <>
          <Heading as="h3" size="sm" mt="2" mb="1">
            Next runs ({schedule.timezone})
          </Heading>
          <List.Root ps="5">
            {schedule.nextRunTimes.map((t, i) => (
              <List.Item key={i}>{formatInZone(t, schedule.timezone)}</List.Item>
            ))}
          </List.Root>
        </>
      )}
    </Section>
  );
}
