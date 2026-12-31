// Owns shared file drag/drop state and event handlers for ACP targets.
export class DragDrop {
  #isDraggingFile = $state(false);

  get isDraggingFile() {
    return this.#isDraggingFile;
  }

  handleDragOver(event: DragEvent) {
    event.preventDefault();
    this.#isDraggingFile = true;
  }

  handleDragLeave(event: DragEvent) {
    const relatedTarget = event.relatedTarget as Node;
    if (!relatedTarget || !document.body.contains(relatedTarget)) {
      this.#isDraggingFile = false;
    }
  }

  handleDrop() {
    this.#isDraggingFile = false;
  }
}
