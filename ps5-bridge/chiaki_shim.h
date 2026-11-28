#ifndef BEAM_CHIAKI_SHIM_H
#define BEAM_CHIAKI_SHIM_H

#include <stdint.h>
#include <stddef.h>
#include <stdbool.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct beam_ps5_session beam_ps5_session_t;

typedef struct beam_ps5_probe_result {
	int state; // 0=unknown/offline, 1=ready, 2=standby
	char host_addr[64];
	char host_name[128];
	char host_id[64];
	char host_type[32];
	int is_ps5;
} beam_ps5_probe_result_t;

// Initialize chiaki global library (Winsock etc.)
int beam_chiaki_global_init(void);

// Probe LAN (or a specific host IP if target_host != NULL && target_host[0] != 0) for a PS5.
// If match_host_id is non-empty, prefers matching host_id.
// timeout_ms: how long to wait for UDP discovery responses.
int beam_chiaki_probe(const char *target_host, const char *match_host_id, int timeout_ms, beam_ps5_probe_result_t *out);

// Send PS5 Remote Play wakeup packet.
int beam_chiaki_wakeup(const char *host, const char *regist_key_hex, int is_ps5);

typedef struct beam_ps5_regist_result {
	uint8_t regist_key[16];
	uint8_t morning[16];
	char nickname[64];
	char mac[24];
} beam_ps5_regist_result_t;

// Pair directly with a PS5 on the LAN using 8-byte PSN Account ID and 8-digit Remote Play PIN.
int beam_chiaki_regist(const char *host, const uint8_t *account_id, uint32_t pin, int is_ps5,
                       beam_ps5_regist_result_t *out, char *err_buf, size_t err_buf_len);

// Start a Chiaki Remote Play session. handle_id is passed back to Go callbacks.
beam_ps5_session_t *beam_chiaki_session_start(
	uintptr_t handle_id,
	const char *host,
	const uint8_t *regist_key, size_t regist_key_len,
	const uint8_t *morning, size_t morning_len,
	unsigned int width, unsigned int height, unsigned int fps, unsigned int bitrate,
	int is_ps5,
	char *err_buf, size_t err_buf_len);

void beam_chiaki_session_set_controller(
	beam_ps5_session_t *s,
	uint32_t buttons,
	uint8_t l2, uint8_t r2,
	int16_t lx, int16_t ly, int16_t rx, int16_t ry,
	uint8_t touch_active, uint16_t tx, uint16_t ty);

void beam_chiaki_session_request_idr(beam_ps5_session_t *s);
int beam_chiaki_session_goto_bed(beam_ps5_session_t *s);
void beam_chiaki_session_stop_and_free(beam_ps5_session_t *s);

#ifdef __cplusplus
}
#endif

#endif
