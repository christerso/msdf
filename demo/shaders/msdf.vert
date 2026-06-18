#version 450

// Per-vertex: position in screen pixels (top-left origin), atlas UV, RGBA color.
layout(location = 0) in vec2 inPos;
layout(location = 1) in vec2 inUV;
layout(location = 2) in vec4 inColor;

// Push constant carries the orthographic transform mapping screen pixels to
// Vulkan clip space (Y down) plus the atlas pxRange used by the fragment stage.
layout(push_constant) uniform Push {
    vec2 scale;  // 2/screenW, 2/screenH
    vec2 offset; // -1, -1
    float pxRange;
    float _pad0;
    float _pad1;
    float _pad2;
} pc;

layout(location = 0) out vec2 vUV;
layout(location = 1) out vec4 vColor;

void main() {
    vec2 clip = inPos * pc.scale + pc.offset;
    gl_Position = vec4(clip, 0.0, 1.0);
    vUV = inUV;
    vColor = inColor;
}
