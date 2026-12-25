// SPDX-License-Identifier: BSD-2-Clause
import { useForm } from "@tanstack/react-form";
import { useState } from "react";
import { toast } from "sonner";
import { useCreateUser } from "@/api/hooks";
import { TextField } from "@/components/form-field";
import { Alert, AlertDescription } from "@/components/ui/alert";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { errorMessage } from "@/lib/errors";
import {
  fieldError,
  trimUsername,
  validateConfirm,
  validateNewPassword,
  validateUsername,
} from "@/lib/validation";

export function CreateUserDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const create = useCreateUser();
  const [error, setError] = useState<string | null>(null);

  const form = useForm({
    defaultValues: { username: "", password: "", confirm: "", isAdmin: false },
    onSubmit: async ({ value }) => {
      setError(null);
      try {
        await create.mutateAsync({
          username: trimUsername(value.username),
          password: value.password,
          isAdmin: value.isAdmin,
        });
        toast.success(`User ${trimUsername(value.username)} created.`);
        form.reset();
        onOpenChange(false);
      } catch (e) {
        setError(errorMessage(e));
      }
    },
  });

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (!o) {
          form.reset();
          setError(null);
        }
        onOpenChange(o);
      }}
    >
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Create user</DialogTitle>
          <DialogDescription>The new user can sign in right away.</DialogDescription>
        </DialogHeader>
        <form
          noValidate
          className="space-y-3"
          onSubmit={(e) => {
            e.preventDefault();
            e.stopPropagation();
            void form.validateAllFields("submit").then(() => form.handleSubmit());
          }}
        >
          {error && (
            <Alert variant="destructive">
              <AlertDescription>{error}</AlertDescription>
            </Alert>
          )}
          <form.Field
            name="username"
            validators={{
              onBlur: ({ value }) => validateUsername(value),
              onSubmit: ({ value }) => validateUsername(value),
            }}
          >
            {(field) => (
              <TextField
                id="new-username"
                label="Username"
                autoComplete="off"
                value={field.state.value}
                error={fieldError(field.state.meta.errors)}
                onChange={field.handleChange}
                onBlur={field.handleBlur}
              />
            )}
          </form.Field>
          <form.Field
            name="password"
            validators={{
              onBlur: ({ value }) => validateNewPassword(value),
              onSubmit: ({ value }) => validateNewPassword(value),
            }}
          >
            {(field) => (
              <TextField
                id="new-password"
                label="Password"
                type="password"
                autoComplete="new-password"
                value={field.state.value}
                error={fieldError(field.state.meta.errors)}
                onChange={field.handleChange}
                onBlur={field.handleBlur}
              />
            )}
          </form.Field>
          <form.Field
            name="confirm"
            validators={{
              onBlur: ({ value, fieldApi }) =>
                validateConfirm(value, fieldApi.form.getFieldValue("password")),
              onSubmit: ({ value, fieldApi }) =>
                validateConfirm(value, fieldApi.form.getFieldValue("password")),
            }}
          >
            {(field) => (
              <TextField
                id="new-confirm"
                label="Confirm password"
                type="password"
                autoComplete="new-password"
                value={field.state.value}
                error={fieldError(field.state.meta.errors)}
                onChange={field.handleChange}
                onBlur={field.handleBlur}
              />
            )}
          </form.Field>
          <form.Field name="isAdmin">
            {(field) => (
              <div className="flex items-center gap-2">
                <input
                  id="new-admin"
                  type="checkbox"
                  className="size-4 accent-primary"
                  checked={field.state.value}
                  onChange={(e) => field.handleChange(e.target.checked)}
                />
                <Label htmlFor="new-admin">Administrator</Label>
              </div>
            )}
          </form.Field>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <form.Subscribe selector={(s) => s.isSubmitting}>
              {(submitting) => (
                <Button type="submit" disabled={submitting}>
                  {submitting ? "Creating..." : "Create user"}
                </Button>
              )}
            </form.Subscribe>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
