import {
  Group,
  Mesh,
  MeshPhysicalMaterial,
  OrthographicCamera,
  PlaneGeometry,
  Quaternion,
  Scene,
  ShaderMaterial,
  Vector3,
  WebGLRenderer,
} from "three";
import { GLTFLoader } from "three/addons/loaders/GLTFLoader.js";
import modelUrl from "./amber-hero.glb?url";
import { amberOptics, readField } from "./amberOptics.js";

export async function loadAmberScene(
  canvas: HTMLCanvasElement,
  signal: AbortSignal,
  initialDark: boolean,
) {
  const response = await fetch(modelUrl, { signal });
  if (!response.ok) throw new Error(`Amber model request failed (${response.status})`);
  const {
    scene: model,
    cameras: [camera],
    parser,
  } = await new GLTFLoader().parseAsync(await response.arrayBuffer(), "");
  function disposeModel() {
    model.traverse((node) => {
      if (!(node instanceof Mesh)) return;
      node.geometry.dispose();
      const materials = Array.isArray(node.material) ? node.material : [node.material];
      for (const material of materials) {
        material.dispose();
      }
    });
  }

  const shell = model.getObjectByName("Amber_block");
  const chevron = model.getObjectByName("Chevron");
  const pockets = model.getObjectByName("Air_pockets");
  if (
    !(shell instanceof Mesh) ||
    !(shell.material instanceof MeshPhysicalMaterial) ||
    !chevron ||
    !pockets ||
    !(camera instanceof OrthographicCamera)
  ) {
    disposeModel();
    throw new Error("Amber hero is missing its resin, inclusions or studio camera");
  }
  const [surfaceField, markField] = await Promise.all([
    readField(parser, shell.userData.distanceField, true),
    readField(parser, chevron.userData.distanceField, false),
  ]);
  function disposeAsset() {
    surfaceField.texture.dispose();
    markField.texture.dispose();
    disposeModel();
  }
  if (signal.aborted) {
    disposeAsset();
    return;
  }

  let renderer: WebGLRenderer;
  try {
    renderer = new WebGLRenderer({ canvas, antialias: true, alpha: true });
  } catch (error) {
    disposeAsset();
    throw error;
  }
  renderer.setClearColor(0, 0);
  const scene = new Scene();
  scene.add(model);
  scene.attach(camera);

  // Extend the original square hero framing to reveal the floor at its feet.
  camera.left *= 1.7;
  camera.right *= 1.7;
  camera.bottom *= 1.7;
  // Match the taller canvas so the resting pose stays anchored while corners rise.
  camera.top += (camera.top - camera.bottom) * 0.25;
  // The mirrored mesh can extend below the base framing during a tumble.
  camera.bottom -= (camera.right - camera.left) / 8;
  camera.updateProjectionMatrix();

  // Every vertex stays inside this sphere as the blob spins around its pivot.
  const vertex = new Vector3();
  let radiusSquared = 0;
  model.updateWorldMatrix(true, true);
  model.traverse((node) => {
    if (!(node instanceof Mesh)) return;
    const positions = node.geometry.getAttribute("position");
    for (let i = 0; i < positions.count; i++) {
      vertex.fromBufferAttribute(positions, i).applyMatrix4(node.matrixWorld);
      radiusSquared = Math.max(radiusSquared, vertex.distanceToSquared(model.position));
    }
  });
  const spinRadius = Math.sqrt(radiusSquared);
  model.position.y += 0.36 * spinRadius;
  const floorY = model.position.y - 1.15 * spinRadius;
  const mirror = new Group();
  mirror.scale.y = -1;
  mirror.position.y = 2 * floorY;
  const resin = shell.material;
  const darkStudio = { value: Number(initialDark) };
  const makeSurface = (mirrored: boolean) =>
    amberOptics(
      resin,
      surfaceField,
      markField,
      pockets.userData.airSpheres,
      floorY,
      1.65 * spinRadius,
      mirrored,
      darkStudio,
    );
  shell.material = makeSurface(false);
  // The shell shader traces the interior data exported from these meshes.
  chevron.visible = false;
  pockets.visible = false;
  const reflection = new Group();
  reflection.position.copy(model.position);
  const reflectedShell = new Mesh(shell.geometry, makeSurface(true));
  reflection.add(reflectedShell);
  mirror.add(reflection);
  scene.add(mirror);

  const floor = new Mesh(
    new PlaneGeometry(5, 4.2),
    new ShaderMaterial({
      uniforms: { darkStudio },
      transparent: true,
      depthWrite: false,
      vertexShader: `
      varying vec2 floorUV;
      void main() {
        floorUV = uv * 2.0 - 1.0;
        gl_Position = projectionMatrix * modelViewMatrix * vec4(position, 1.0);
      }`,
      fragmentShader: `
      uniform float darkStudio;
      varying vec2 floorUV;
      void main() {
        float radius = dot(floorUV, floorUV);
        float pool = 1.0 - smoothstep(0.0, 1.0, radius);
        float shadow = exp(-8.0 * radius);
        vec3 tone = mix(vec3(0.21, 0.20, 0.18), vec3(0.07, 0.05, 0.035), shadow);
        tone = mix(tone, vec3(0.), darkStudio);
        gl_FragColor = vec4(tone, pool * (0.15 + 0.10 * shadow));
        #include <colorspace_fragment>
      }`,
    }),
  );
  floor.rotation.x = -Math.PI / 2;
  floor.position.y = floorY;
  floor.renderOrder = 1;
  scene.add(floor);

  function resize() {
    renderer.setPixelRatio(Math.min(window.devicePixelRatio, 1.5));
    renderer.setSize(Math.max(1, canvas.clientWidth), Math.max(1, canvas.clientHeight), false);
    renderer.render(scene, camera);
  }
  const observer = new ResizeObserver(resize);
  signal.addEventListener(
    "abort",
    () => {
      observer.disconnect();
      resin.dispose();
      reflectedShell.material.dispose();
      floor.material.dispose();
      floor.geometry.dispose();
      disposeAsset();
      renderer.dispose();
      renderer.forceContextLoss();
    },
    { once: true },
  );
  observer.observe(canvas);
  resize();
  const axis = new Vector3();
  const rest = model.quaternion.clone();
  const twist = rest.clone();
  const rotation = new Quaternion();
  let lastPitch = 0;
  let lastYaw = 0;

  function screenRotation(pitch: number, yaw: number) {
    const angle = Math.hypot(pitch, yaw);
    if (!angle) return rotation.identity();
    axis.set(pitch, yaw, 0).divideScalar(angle).applyQuaternion(camera.quaternion);
    return rotation.setFromAxisAngle(axis, angle);
  }

  function rotate(pitch: number, yaw: number, springWeight?: number) {
    if (springWeight === undefined) {
      // Follow each drag delta in screen space. A curved drag can also leave a
      // twist that the two accumulated angles alone cannot represent.
      model.quaternion.premultiply(screenRotation(pitch - lastPitch, yaw - lastYaw));
      twist.copy(screenRotation(pitch, yaw)).invert().multiply(model.quaternion);
    } else {
      model.quaternion.slerpQuaternions(rest, twist, springWeight);
      model.quaternion.premultiply(screenRotation(pitch, yaw));
    }
    lastPitch = pitch;
    lastYaw = yaw;
    reflection.quaternion.copy(model.quaternion);
    renderer.render(scene, camera);
  }
  function setDark(dark: boolean) {
    if (darkStudio.value === Number(dark)) return;
    darkStudio.value = Number(dark);
    renderer.render(scene, camera);
  }
  return { rotate, setDark };
}
