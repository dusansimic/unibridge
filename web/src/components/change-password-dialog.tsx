// SPDX-License-Identifier: BSD-2-Clause
import { useForm } from "@tanstack/react-form";
import { useState } from "react";
import { toast } from "sonner";
import { useChangePassword } from "@/api/hooks";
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
import { errorMessage } from "@/lib/errors";
import { fieldError, validateConfirm, validateNewPassword } from "@/lib/validation";

export function ChangePasswordDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const change = useChangePassword();
  const [error, setError] = useState<string | null>(null);

  const form = useForm({
    defaultValues: { oldPassword: "", newPassword: "", confirm: "" },
    onSubmit: async ({ value }) => {
      setError(null);
      try {
        await change.mutateAsync({
          userId: 0n,
          oldPassword: value.oldPassword,
          newPassword: value.newPassword,
        });
        toast.success("Password changed.");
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
          <DialogTitle>Change password</DialogTitle>
          <DialogDescription>Change the password of your own account.</DialogDescription>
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
            name="oldPassword"
            validators={{
              onSubmit: ({ value }) =>
                value.length === 0 ? "Current password is required" : undefined,
            }}
          >
            {(field) => (
              <TextField
                id="old-password"
                label="Current password"
                type="password"
                autoComplete="current-password"
                value={field.state.value}
                error={fieldError(field.state.meta.errors)}
                onChange={field.handleChange}
                onBlur={field.handleBlur}
              />
            )}
          </form.Field>
          <form.Field
            name="newPassword"
            validators={{
              onBlur: ({ value }) => validateNewPassword(value),
              onSubmit: ({ value }) => validateNewPassword(value),
            }}
          >
            {(field) => (
              <TextField
                id="change-new-password"
                label="New password"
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
                validateConfirm(value, fieldApi.form.getFieldValue("newPassword")),
              onSubmit: ({ value, fieldApi }) =>
                validateConfirm(value, fieldApi.form.getFieldValue("newPassword")),
            }}
          >
            {(field) => (
              <TextField
                id="change-confirm"
                label="Confirm new password"
                type="password"
                autoComplete="new-password"
                value={field.state.value}
                error={fieldError(field.state.meta.errors)}
                onChange={field.handleChange}
                onBlur={field.handleBlur}
              />
            )}
          </form.Field>
          <DialogFooter>
            <Button type="button" variant="outline" onClick={() => onOpenChange(false)}>
              Cancel
            </Button>
            <form.Subscribe selector={(s) => s.isSubmitting}>
              {(submitting) => (
                <Button type="submit" disabled={submitting}>
                  {submitting ? "Saving..." : "Change password"}
                </Button>
              )}
            </form.Subscribe>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}
