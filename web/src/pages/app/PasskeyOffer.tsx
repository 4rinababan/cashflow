import { useMutation, useQueryClient } from "@tanstack/react-query";
import { passkeysApi } from "../../api/passkeys";
import { Button, ErrorBox } from "../../components/ui";
import { passkeysSupported } from "../../lib/webauthn";
import { deviceName } from "./device";

/** Shown once after signup: offer a passkey for the next sign-in. */
export default function PasskeyOffer({ onClose }: { onClose: () => void }) {
  const queryClient = useQueryClient();
  const add = useMutation({
    mutationFn: () => passkeysApi.add(deviceName()),
    onSuccess: async (added) => {
      if (!added) return;
      await queryClient.invalidateQueries({ queryKey: ["passkeys"] });
      onClose();
    },
  });
  if (!passkeysSupported()) return null;
  return (
    <div className="mb-6 rounded-2xl bg-brand/5 p-5 ring-1 ring-brand/20">
      <p className="font-semibold text-navy">🔐 Aktifkan passkey?</p>
      <p className="mt-1 text-sm text-slate-600">Lain kali masuk cukup dengan sidik jari, wajah, atau PIN perangkat ini, tanpa kata sandi.</p>
      <div className="mt-3">
        <ErrorBox error={add.error} />
      </div>
      <div className="mt-3 flex gap-2">
        <Button busy={add.isPending} onClick={() => add.mutate()}>
          Aktifkan
        </Button>
        <Button variant="ghost" onClick={onClose}>
          Nanti saja
        </Button>
      </div>
    </div>
  );
}
