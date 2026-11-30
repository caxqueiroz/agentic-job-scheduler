import { Alert, Heading, List, Text } from "@chakra-ui/react";

import { timestampMs } from "@bufbuild/protobuf/wkt";

import { formatInZone } from "../../format";
import type { JobSchedule } from "../../gen/ajs/v1/schedule_pb";
import { utcTitle } from "../../time";
import { AppLink } from "../../ui/AppLink";
import { Section } from "../../ui/Section";

// ScheduleSection shows the job's current schedule: its rule, the next
// runs in the schedule's own time zone, and the calendar's coverage warning.
export function ScheduleSection({ schedule }: { schedule: JobSchedule }) {
  return (
    <Section title="Schedule">
      <Text>{schedule.description}</Text>
      {schedule.calendar && (
        <Text>
          Calendar: <AppLink to={`/calendars/${encodeURIComponent(schedule.calendar)}`}>{schedule.calendar}</AppLink>
        </Text>
      )}
      {schedule.paused && <Text color="fg.muted">Paused{schedule.pauseNote ? `: ${schedule.pauseNote}` : ""}</Text>}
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
              <List.Item key={i} title={t ? utcTitle(new Date(timestampMs(t))) : undefined}>
                {formatInZone(t, schedule.timezone)}
              </List.Item>
            ))}
          </List.Root>
        </>
      )}
    </Section>
  );
}
