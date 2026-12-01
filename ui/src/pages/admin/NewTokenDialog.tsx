import {
  Box,
  Button,
  Checkbox,
  Dialog,
  Flex,
  Input,
  Portal,
  Text,
  chakra,
} from "@chakra-ui/react";
import { useState } from "react";
import { LuX } from "react-icons/lu";

import { errorMessage } from "../../api";
import { Scope, type Token } from "../../gen/ajs/v1/token_pb";
import { useClients } from "../../useSession";
import { dismissProps, type Stage } from "./dialogStage";
import { maxNameLength, nameBytes, scopeOptions } from "./scopes";
import { SecretBox } from "../../ui/SecretBox";

type Props = {
  open: boolean;
  onClose: () => void;
  // Called once a token was created, so the caller can reload its table.
  onCreated: () => void;
};

// NewTokenDialog creates a token and shows its secret once. The secret lives
// only in the dialog's state, so it is gone when the dialog closes.
export function NewTokenDialog({ open, onClose, onCreated }: Props) {
  // Only the stage is lifted here, never the secret.
  const [stage, setStage] = useState<Stage>("form");
  const close = () => {
    setStage("form");
    onClose();
  };
  return (
    <Dialog.Root
      lazyMount
      unmountOnExit
      open={open}
      {...dismissProps(stage, close)}
      placement="center"
      scrollBehavior="inside"
    >
      <Portal>
        <Dialog.Backdrop />
        <Dialog.Positioner>
          <Dialog.Content maxW="lg" aria-label="New token">
            {/* Mounted only while open, so the secret is dropped the moment the dialog closes, not after its exit animation. */}
            {open && (
              <NewTokenBody
                onClose={close}
                onCreated={onCreated}
                onStage={setStage}
              />
            )}
          </Dialog.Content>
        </Dialog.Positioner>
      </Portal>
    </Dialog.Root>
  );
}

function NewTokenBody({
  onClose,
  onCreated,
  onStage,
}: Omit<Props, "open"> & { onStage: (s: Stage) => void }) {
  const { tokens } = useClients();
  const [name, setName] = useState("");
  const [scopes, setScopes] = useState<Scope[]>([Scope.READ]);
  const [touched, setTouched] = useState(false);
  const [busy, setBusy] = useState(false);
  const [serverError, setServerError] = useState<string | null>(null);
  const [created, setCreated] = useState<{
    token: Token;
    secret: string;
  } | null>(null);

  const trimmed = name.trim();
  const nameError =
    trimmed === ""
      ? "Name is required"
      : nameBytes(trimmed) > maxNameLength
        ? `At most ${maxNameLength} bytes`
        : undefined;
  const scopeError =
    scopes.length === 0 ? "Pick at least one scope" : undefined;

  const submit = async () => {
    setTouched(true);
    setServerError(null);
    if (nameError || scopeError) return;
    setBusy(true);
    onStage("busy");
    let shown = false;
    try {
      // The scopes go in the order of the list, whatever order they were ticked in.
      const out = await tokens.createToken({
        name: trimmed,
        scopes: scopeOptions
          .map((o) => o.scope)
          .filter((s) => scopes.includes(s)),
      });
      if (out.token) {
        setCreated({ token: out.token, secret: out.secret });
        shown = true;
      }
      onCreated();
    } catch (err) {
      setServerError(errorMessage(err));
    } finally {
      setBusy(false);
      onStage(shown ? "secret" : "form");
    }
  };

  const header = (
    <Dialog.Header justifyContent="space-between" gap="3">
      <Dialog.Title>New token</Dialog.Title>
      <Dialog.CloseTrigger asChild>
        <Button
          aria-label="Close"
          size="xs"
          variant="ghost"
          type="button"
          disabled={busy}
        >
          <LuX />
        </Button>
      </Dialog.CloseTrigger>
    </Dialog.Header>
  );

  if (created) {
    return (
      <>
        {header}
        <Dialog.Body>
          <Flex direction="column" gap="3">
            <Text fontSize="sm">
              Token <b>{created.token.name}</b> was created.
            </Text>
            <SecretBox label="Token secret" secret={created.secret} />
          </Flex>
        </Dialog.Body>
        <Dialog.Footer>
          <Button type="button" colorPalette="blue" onClick={onClose}>
            Done
          </Button>
        </Dialog.Footer>
      </>
    );
  }

  return (
    <form
      onSubmit={(e) => {
        e.preventDefault();
        void submit();
      }}
      noValidate
    >
      {header}
      <Dialog.Body>
        <Flex direction="column" gap="4">
          <Box>
            <chakra.label
              htmlFor="token-name"
              display="block"
              fontSize="sm"
              fontWeight="medium"
              mb="1"
            >
              Name
            </chakra.label>
            <Input
              id="token-name"
              size="sm"
              value={name}
              onChange={(e) => setName(e.target.value)}
              aria-invalid={touched && !!nameError}
              aria-describedby={
                touched && nameError ? "token-name-error" : undefined
              }
            />
            {touched && nameError && (
              <Text
                id="token-name-error"
                role="alert"
                fontSize="xs"
                color="fg.error"
                mt="1"
              >
                {nameError}
              </Text>
            )}
          </Box>
          <Box role="group" aria-label="Scopes">
            <Text fontSize="sm" fontWeight="medium" mb="1">
              Scopes
            </Text>
            <Flex direction="column" gap="2">
              {scopeOptions.map((o) => (
                <Flex key={o.scope} align="baseline" gap="2" wrap="wrap">
                  <Checkbox.Root
                    size="sm"
                    checked={scopes.includes(o.scope)}
                    onCheckedChange={(e) =>
                      setScopes((cur) =>
                        e.checked === true
                          ? [...cur, o.scope]
                          : cur.filter((s) => s !== o.scope),
                      )
                    }
                  >
                    <Checkbox.HiddenInput />
                    <Checkbox.Control />
                    <Checkbox.Label>{o.label}</Checkbox.Label>
                  </Checkbox.Root>
                  <Text as="span" fontSize="sm" color="fg.muted">
                    {o.hint}
                  </Text>
                </Flex>
              ))}
            </Flex>
            {touched && scopeError && (
              <Text role="alert" fontSize="xs" color="fg.error" mt="1">
                {scopeError}
              </Text>
            )}
          </Box>
          {serverError && (
            <Text
              role="alert"
              color="fg.error"
              fontSize="sm"
              overflowWrap="anywhere"
            >
              {serverError}
            </Text>
          )}
        </Flex>
      </Dialog.Body>
      <Dialog.Footer>
        <Button
          type="button"
          variant="outline"
          onClick={onClose}
          disabled={busy}
        >
          Cancel
        </Button>
        <Button
          type="submit"
          colorPalette="blue"
          loading={busy}
          disabled={busy}
        >
          Create token
        </Button>
      </Dialog.Footer>
    </form>
  );
}
