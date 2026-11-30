import { Box, Flex, Text } from "@chakra-ui/react";
import { Handle, Position, type NodeProps } from "@xyflow/react";

import type { TaskFlowNode } from "./graphNodes";
import { StatusBadge } from "./ui/StatusBadge";

const hidden = { visibility: "hidden" } as const;

// TaskNode is the inside of a node: ID and kind on the left, badge on the right.
export function TaskNode({ data }: NodeProps<TaskFlowNode>) {
  return (
    <Flex align="center" justify="space-between" gap="2" h="full" px="2" overflow="hidden">
      <Handle type="target" position={Position.Left} isConnectable={false} style={hidden} />
      <Box minW="0">
        <Text fontSize="13px" fontWeight="semibold" lineHeight="1.2" truncate title={data.id}>
          {data.id}
          {data.fanOut ? " ×n" : ""}
        </Text>
        <Text fontSize="11px" color="fg.muted" lineHeight="1.2">
          {data.kind}
        </Text>
      </Box>
      {data.status !== "" && <StatusBadge status={data.status} />}
      <Handle type="source" position={Position.Right} isConnectable={false} style={hidden} />
    </Flex>
  );
}
