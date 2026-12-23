import { ref } from 'vue'

// Account views stay mounted while switching tabs. Invalidate temporary
// reveals without storing addresses or a visibility preference.
export const privacyRevision = ref(0)

export function hideEmails() {
  privacyRevision.value++
}
