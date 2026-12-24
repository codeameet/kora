#include <stdint.h>
#include <string.h>

static volatile uint8_t  g_reg_u8  = 0x00u;
static volatile uint16_t g_reg_u16 = 0x0000u;
static volatile uint32_t g_reg_u32 = 0xCAFE0000u;

struct SimSensor {
    int32_t x;
    int32_t y;
};

uint64_t sim_reg_u8_addr(void) {
    return (uint64_t)(uintptr_t)&g_reg_u8;
}

uint64_t sim_reg_u16_addr(void) {
    return (uint64_t)(uintptr_t)&g_reg_u16;
}

uint64_t sim_reg_u32_addr(void) {
    return (uint64_t)(uintptr_t)&g_reg_u32;
}

uint8_t sim_read_raw_u8(void) {
    return g_reg_u8;
}

uint16_t sim_read_raw_u16(void) {
    return g_reg_u16;
}

uint32_t sim_read_raw_u32(void) {
    return g_reg_u32;
}

int32_t sim_str_len(const char *s) {
    return (int32_t)strlen(s);
}

int32_t sim_sensor_sum(struct SimSensor s) {
    return s.x + s.y;
}

struct SimSensor sim_make_sensor(int32_t x, int32_t y) {
    struct SimSensor s;
    s.x = x;
    s.y = y;
    return s;
}
