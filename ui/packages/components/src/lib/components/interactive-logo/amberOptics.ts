import {
  Data3DTexture,
  LinearFilter,
  MeshPhysicalMaterial,
  RedFormat,
  RGFormat,
  ShaderMaterial,
  Vector3,
} from "three";
import type { GLTFParser } from "three/addons/loaders/GLTFLoader.js";

interface FieldSpec {
  bufferView: number;
  origin: [number, number, number];
  size: number;
  voxel: number;
  range: number;
}

export async function readField(parser: GLTFParser, spec: FieldSpec, hasDensity: boolean) {
  const data = await parser.getDependency("bufferView", spec.bufferView);
  const texture = new Data3DTexture(new Uint8Array(data), spec.size, spec.size, spec.size);
  texture.format = hasDensity ? RGFormat : RedFormat;
  texture.minFilter = texture.magFilter = LinearFilter;
  texture.needsUpdate = true;
  return {
    texture,
    origin: new Vector3(...spec.origin),
    extent: spec.size * spec.voxel,
    range: spec.range,
  };
}

type Field = Awaited<ReturnType<typeof readField>>;

export function amberOptics(
  resin: MeshPhysicalMaterial,
  shell: Field,
  mark: Field,
  airSpheres: number[],
  floorY: number,
  fadeDistance: number,
  mirrored: boolean,
  darkStudio: { value: number },
) {
  const absorption = resin.attenuationColor
    .toArray()
    .map((c) => -Math.log(Math.max(0.001, c)) / resin.attenuationDistance);
  return new ShaderMaterial({
    transparent: mirrored,
    depthWrite: !mirrored,
    uniforms: {
      shell: { value: shell.texture },
      shellOrigin: { value: shell.origin },
      shellExtent: { value: shell.extent },
      shellRange: { value: shell.range },
      mark: { value: mark.texture },
      markOrigin: { value: mark.origin },
      markExtent: { value: mark.extent },
      markRange: { value: mark.range },
      airSpheres: { value: new Float32Array(airSpheres) },
      ior: { value: resin.ior },
      absorption: { value: new Vector3(...absorption) },
      floorY: { value: floorY },
      fadeDistance: { value: fadeDistance },
      darkStudio,
      mirrorY: { value: mirrored ? -1 : 1 },
    },
    defines: { AIR_COUNT: airSpheres.length / 4 },
    vertexShader: `
      varying vec3 localPosition;
      varying vec3 localNormal;
      void main() {
        localPosition = position;
        localNormal = normal;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }`,
    fragmentShader: `
      uniform highp sampler3D shell, mark;
      uniform float shellExtent, shellRange, markExtent, markRange, ior, floorY, fadeDistance, mirrorY;
      uniform float darkStudio;
      uniform vec3 shellOrigin, markOrigin, absorption;
      uniform vec4 airSpheres[AIR_COUNT];
      uniform mat4 modelMatrix, modelViewMatrix;
      varying vec3 localPosition;
      varying vec3 localNormal;

      float panel(vec3 ray, vec3 direction, vec2 size) {
        vec3 right = normalize(cross(vec3(0., 1., 0.), direction));
        vec3 up = cross(direction, right);
        float facing = dot(ray, direction);
        vec2 uv = abs(vec2(dot(ray, right), dot(ray, up))) / max(0.001, facing);
        vec2 edges = 1.0 - smoothstep(0.60 * size, size, uv);
        return edges.x * edges.y * step(0., facing);
      }
      // Feathered key, shoulder and strip lights, fixed in studio space.
      vec3 studio(vec3 ray) {
        float sky = smoothstep(-0.8, 0.8, ray.y);
        vec3 ground = mix(vec3(1.45, 1.32, 1.06), vec3(0.165, 0.135, 0.10), darkStudio);
        vec3 ceiling = mix(vec3(0.44, 0.46, 0.48), vec3(0.063, 0.073, 0.088), darkStudio);
        vec3 radiance = mix(ground, ceiling, sky);
        vec3 power = mix(vec3(1.), vec3(0.19, 0.085, 0.10), darkStudio);
        radiance *= 1.0 - 0.86 * smoothstep(0.25, 0.94, dot(ray, normalize(vec3(0.9,0.2,-0.5))));
        radiance += power.x * vec3(10., 9.4, 8.6) * panel(ray, normalize(vec3(-2.8,2.2,-2.8)), vec2(0.50,0.20));
        radiance += power.y * vec3(8., 7.7, 6.6) * panel(ray, normalize(vec3(-1.8,3.2,1.8)), vec2(0.48,0.14));
        radiance += power.z * vec3(9., 8.2, 6.4) * panel(ray, normalize(vec3(3.6,0.9,2.6)), vec2(0.035,0.58));
        return radiance;
      }

      vec2 slab(vec3 p, vec3 ray, vec3 origin, float extent) {
        vec3 invRay = mix(vec3(-1.), vec3(1.), step(vec3(0.),ray)) / max(abs(ray),vec3(0.00001));
        vec3 a = (origin-p)*invRay, b = (origin+extent-p)*invRay;
        vec3 lo = min(a,b), hi = max(a,b);
        return vec2(max(max(lo.x,lo.y),lo.z), min(min(hi.x,hi.y),hi.z));
      }
      float shellDistance(vec3 p) {
        return (texture(shell, (p-shellOrigin)/shellExtent).r - 0.5) * shellRange;
      }
      vec3 exitNormal(vec3 p) {
        vec3 e = vec3(0.048,0.,0.);
        return normalize(vec3(shellDistance(p+e.xyy)-shellDistance(p-e.xyy),
                              shellDistance(p+e.yxy)-shellDistance(p-e.yxy),
                              shellDistance(p+e.yyx)-shellDistance(p-e.yyx)));
      }
      // Working backwards from the enclosing cube finds the far interface
      // even when the entry point is on the same zero-distance surface.
      float exitDistance(vec3 p, vec3 ray) {
        float t = slab(p,ray,shellOrigin,shellExtent).y;
        for (int i=0; i<12; ++i) {
          float d = shellDistance(p+t*ray);
          if (d < 0.003) break;
          t -= d;
        }
        return max(0., t);
      }
      float markDistance(vec3 p) {
        return (texture(mark,(p-markOrigin)/markExtent).r - 0.5) * markRange;
      }
      float findMark(vec3 p, vec3 ray, float limit) {
        vec2 bounds = slab(p, ray, markOrigin, markExtent);
        float t = max(0.,bounds.x);
        for (int i=0; i<30; ++i) {
          if (t > min(limit,bounds.y)) break;
          float d = markDistance(p+t*ray);
          if (d < 0.002) return t;
          t += max(0.002,d);
        }
        return limit;
      }

      void main() {
        // Every transform is rigid, including the mirrored floor specimen.
        mat3 world = mat3(modelMatrix);
        vec3 incident = normalize(transpose(mat3(modelViewMatrix)) * vec3(0.,0.,-1.));
        vec3 n = normalize(mix(normalize(localNormal), exitNormal(localPosition), 0.55));
        vec3 ray = refract(incident, n, 1.0 / ior);
        float travel = exitDistance(localPosition, ray);
        vec3 exitPoint = localPosition + travel * ray;
        vec3 backNormal = exitNormal(exitPoint);
        vec3 handedness = vec3(1., mirrorY, 1.);
        float cosExit = clamp(dot(ray,backNormal),0.,1.);
        float discriminant = 1. - ior*ior*(1.-cosExit*cosExit);
        vec3 transmitted = ior*ray + (sqrt(max(0.,discriminant))-ior*cosExit)*backNormal;
        vec3 bounced = reflect(ray,backNormal);
        float f0 = pow((ior-1.)/(ior+1.),2.);
        float internalFresnel = mix(f0,1.,1.-smoothstep(-0.07,0.24,discriminant));
        vec3 backlight = studio(handedness*(world*normalize(transmitted)));
        float total = travel;
        if (internalFresnel > 0.06) {
          float second = exitDistance(exitPoint, bounced);
          vec3 wall = exitNormal(exitPoint + second*bounced);
          float cosine = clamp(dot(bounced,wall),0.,1.);
          float k = 1.-ior*ior*(1.-cosine*cosine);
          vec3 through = normalize(ior*bounced + (sqrt(max(0.,k))-ior*cosine)*wall);
          vec3 indirect = mix(studio(handedness*(world*reflect(bounced,wall))),
                              studio(handedness*(world*through)), smoothstep(-0.06,0.20,k));
          backlight = mix(backlight, indirect, internalFresnel);
          total += internalFresnel * second;
        }
        float hit = findMark(localPosition, ray, travel);
        if (hit < travel) {
          total = hit;
          vec3 p = localPosition + hit*ray;
          vec3 e = vec3(0.008,0.,0.);
          vec3 face = normalize(vec3(markDistance(p+e.xyy)-markDistance(p-e.xyy),
                                     markDistance(p+e.yxy)-markDistance(p-e.yxy),
                                     markDistance(p+e.yyx)-markDistance(p-e.yyx)));
          float edge = pow(1.0 - clamp(dot(-ray,face),0.,1.), 3.);
          backlight = vec3(0.009,0.005,0.003) + (0.035 + edge * 0.14) * studio(handedness * (world * reflect(ray,face)));
        }
        // Tiny spherical air interfaces use analytic intersections.
        for (int i=0; i<AIR_COUNT; ++i) {
          vec4 bubble = airSpheres[i];
          vec3 delta = localPosition - bubble.xyz;
          float b = dot(delta, ray);
          float h = b*b - dot(delta,delta) + bubble.w*bubble.w;
          if (h <= 0.) continue;
          float t = -b - sqrt(h);
          if (t < 0. || t >= min(hit,travel)) continue;
          hit = t;
          vec3 face = normalize(delta+t*ray);
          vec3 bent = refract(ray,face,ior);
          float rim = 1.-smoothstep(0.,0.18,dot(bent,bent));
          backlight = mix(backlight, studio(handedness*(world*reflect(ray,face))), 0.30 + 0.65*rim);
        }
        float cloudA = texture(shell,(localPosition+0.32*hit*ray-shellOrigin)/shellExtent).g;
        float cloudB = texture(shell,(localPosition+0.68*hit*ray-shellOrigin)/shellExtent).g;
        float density = 0.28 + 0.68 * (cloudA + cloudB) * 0.5;
        vec3 body = backlight * exp(-absorption * total * density);

        float fresnel = f0 + (1.-f0) * pow(1. - clamp(dot(-incident,n),0.,1.), 5.);
        vec3 highlight = studio(handedness * (world * reflect(incident,n)));
        float alpha = 1.;
        if (mirrorY < 0.) {
          float below = floorY - (modelMatrix * vec4(localPosition,1.)).y;
          alpha = mix(0.32, 0.13, darkStudio) * (1. - smoothstep(0., fadeDistance, below));
        }
        vec3 color = mix(body,highlight,fresnel);
        // Roll off the bright studio strips before converting to the display.
        color = min(color,vec3(0.76)) + 0.24 * (1.-exp(-max(color-0.76,vec3(0.))/0.24));
        gl_FragColor = vec4(color,alpha);
        #include <colorspace_fragment>
      }`,
  });
}
