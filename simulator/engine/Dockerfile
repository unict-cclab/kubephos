FROM python:3.13-slim
LABEL io.kubephos.component=simulator
WORKDIR /app
COPY requirements.txt ./
# The packages keep their license files beside their code, in site-packages.
RUN pip install --no-cache-dir -r requirements.txt
COPY calibrate.py cluster.py deschedulers.py placement.py schedulers.py server.py reference.json ./
# The volume shared with KubePhos takes the owner of this folder.
RUN mkdir /run/simulator && chown 65532:65532 /run/simulator
ENV PYTHONDONTWRITEBYTECODE=1 PYTHONUNBUFFERED=1
USER 65532:65532
ENTRYPOINT ["python", "/app/server.py"]
