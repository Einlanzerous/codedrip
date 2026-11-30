// Set by the API client on any 401, wherever it happened, so the shell can say
// the session expired instead of each view showing its own failure.
import { ref } from 'vue'

export const sessionExpired = ref(false)
