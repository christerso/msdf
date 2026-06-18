#version 450

layout(location = 0) in vec2 vUV;
layout(location = 1) in vec4 vColor;

layout(set = 0, binding = 0) uniform sampler2D atlas;

layout(push_constant) uniform Push {
    vec2 scale;
    vec2 offset;
    float pxRange;
    float _pad0;
    float _pad1;
    float _pad2;
} pc;

layout(location = 0) out vec4 outColor;

float median(float r, float g, float b) {
    return max(min(r, g), min(max(r, g), b));
}

// Chlumsky screen-px-range: converts the signed distance in texture space into
// a per-screen-pixel coverage so edges stay sharp at any scale.
float screenPxRange() {
    vec2 unitRange = vec2(pc.pxRange) / vec2(textureSize(atlas, 0));
    vec2 sts = vec2(1.0) / fwidth(vUV);
    return max(0.5 * dot(unitRange, sts), 1.0);
}

void main() {
    vec4 s = texture(atlas, vUV);
    float msd = median(s.r, s.g, s.b); // multi-channel SDF: sharp corners
    float tsd = s.a;                   // true SDF: no corner clash
    // MTSDF: trust the multi-channel distance, but blend toward the true SDF
    // as the two diverge (the corner-clash artifact at stem terminals). This
    // keeps crisp corners while removing the notches, with a smooth handoff
    // that avoids edge fuzz from a hard switch.
    float w = smoothstep(0.05, 0.20, abs(msd - tsd));
    float sd = mix(msd, tsd, w);
    float d = screenPxRange() * (sd - 0.5);
    float a = clamp(d + 0.5, 0.0, 1.0);
    outColor = vec4(vColor.rgb, vColor.a * a);
}
