FROM python:3.13-alpine
RUN pip install --no-cache-dir "psycopg[binary]"
COPY *.py /app/
CMD ["python","-u","/app/api.py"]
