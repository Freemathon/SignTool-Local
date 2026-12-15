import { Modal } from "bootstrap";
import { byId } from "./dom";

const formToken = byId("formToken", HTMLInputElement);

byId("uploadForm", HTMLFormElement).addEventListener("submit", (event) => {
  formToken.classList.remove("is-invalid", "is-valid");
  if (!/^[0-9]{6}$/.test(formToken.value)) {
    event.preventDefault();
    event.stopPropagation();
    formToken.classList.add("is-invalid");
  }
});

new Modal(byId("uploadModal", HTMLDivElement), { backdrop: "static", keyboard: false }).show();
formToken.focus();
