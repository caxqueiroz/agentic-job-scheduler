import { Box, Flex, Link, Text } from "@chakra-ui/react";
import { Suspense } from "react";
import { NavLink, Outlet, useParams } from "react-router";

import { usePageChrome } from "../../shell/pageChrome";
import { PageHeader } from "../../ui/PageHeader";
import { ErrorState, Loading } from "../../ui/States";
import { jobTabs } from "./tabs";
import { useJobVersion } from "./useJobVersion";

// JobPage is the shell of /jobs/:name/<tab>: crumbs, the job's name and
// description, and the tab bar. The tab itself renders in the Outlet. The
// selected version (?version=N) is kept when moving between tabs.
export function JobPage() {
  const name = useParams().name ?? "";
  const { spec, selected, error } = useJobVersion(name);
  const search = selected > 0 ? `?version=${selected}` : "";
  const base = `/jobs/${encodeURIComponent(name)}`;
  usePageChrome({ crumbs: [{ label: "Job", value: name, to: base }] });
  return (
    <>
      <PageHeader title={name}>{spec?.description && <Text mt="2">{spec.description}</Text>}</PageHeader>
      {error && <ErrorState message={error} />}
      <Box as="nav" aria-label="Job pages" overflowX="auto" borderBottomWidth="1px" mb="4">
        <Flex gap="1" minW="max-content">
          {jobTabs.map((t) => (
            <Link
              key={t.path}
              asChild
              px="3"
              py="2"
              whiteSpace="nowrap"
              textDecoration="none"
              color="fg.muted"
              borderBottomWidth="2px"
              borderColor="transparent"
              mb="-1px"
              _hover={{ color: "fg" }}
              css={{ "&[aria-current=page]": { color: "var(--chakra-colors-fg)", fontWeight: "semibold", borderColor: "currentColor" } }}
            >
              <NavLink to={`${base}/${t.path}${search}`}>{t.label}</NavLink>
            </Link>
          ))}
        </Flex>
      </Box>
      {/* Its own boundary: a tab chunk loading must not blank the shell. */}
      <Suspense fallback={<Loading />}>
        <Outlet />
      </Suspense>
    </>
  );
}
